package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/clientip"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/emailaddress"
	"github.com/strla/performance-reviews/internal/jobs"
)

// The limits on asking for codes, and on wrong codes from one client; the database counts wrong codes for an
// address (20 a day). A code has a one in a million chance per guess, so these keep guessing hopeless and
// stop the app from mailing an address over and over.
const (
	codeRequestsPerAddressMinute = 1
	codeRequestsPerAddressHour   = 5
	codeRequestsPerClient        = 30
	codeFailuresPerClient        = 60
	clientWindowSeconds          = 15 * 60
)

const (
	emailSignInOffDetail = "This server is not set up to send email. Sign in with a passkey, or ask an admin for a sign-in link."
	codeFormatDetail     = "Enter the 6-digit code from the email."
	wrongCodeDetail      = "That code is not right. Check the email and try again."
	codeGoneDetail       = "This code can no longer be used. Ask for a new one."
	tooManyCodesDetail   = "Too many codes were asked for. Try again later."
	tooManyWrongDetail   = "Too many wrong codes. Try again later, or sign in another way."
)

// emailCodesOn reports whether this server sends sign-in codes: it can send email and has the secret that keys
// the codes' HMACs.
func (s *Server) emailCodesOn() bool {
	return s.jobs != nil && s.emailCodeSecret != nil
}

// GetSignInMethods says which ways to sign in this server offers besides passkeys and links.
func (s *Server) GetSignInMethods(_ context.Context, _ GetSignInMethodsRequestObject) (GetSignInMethodsResponseObject, error) {
	methods := GetSignInMethods200JSONResponse{EmailCode: s.emailCodesOn()}
	if s.singleSignOn != nil {
		methods.SingleSignOn = &SingleSignOn{Name: s.singleSignOn.Name()}
	}

	return methods, nil
}

// RequestEmailCode starts a sign-in with a code for an address, and adds the job that emails the code in the
// same transaction. Every valid request does the same work, whether or not the address belongs to anyone, so
// neither the answer nor its timing tells; the job decides whether to send.
func (s *Server) RequestEmailCode(ctx context.Context, request RequestEmailCodeRequestObject) (RequestEmailCodeResponseObject, error) {
	if !s.emailCodesOn() {
		return RequestEmailCode503ApplicationProblemPlusJSONResponse{EmailSignInOffApplicationProblemPlusJSONResponse(problem(http.StatusServiceUnavailable, emailSignInOffDetail))}, nil
	}

	var typed string
	if request.Body != nil {
		typed = request.Body.Email
	}
	email, valid := emailaddress.Normalize(typed)
	if !valid {
		return RequestEmailCode400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, "Enter an email address such as name@example.com."))}, nil
	}

	token, hash := auth.NewToken()
	var retryAfter int32
	err := s.store.AnonymousTx(ctx, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx) error {
		// The client's limit counts every request, so a client over it cannot use up an address's limits.
		wait, err := q.HitRateLimit(ctx, clientCodeRequestLimit(clientip.Key(clientip.From(ctx))))
		if err != nil || wait > 0 {
			retryAfter = wait
			return err
		}

		// An address's limits count only the codes it was sent: a refused request leaves them as they were.
		limits := addressCodeRequestLimits(email)
		for _, limit := range limits {
			wait, err := q.RateLimitWait(ctx, db.RateLimitWaitParams(limit))
			if err != nil {
				return err
			}
			retryAfter = max(retryAfter, wait)
		}
		if retryAfter > 0 {
			return nil
		}
		for _, limit := range limits {
			wait, err := q.HitRateLimit(ctx, limit)
			if err != nil {
				return err
			}
			if wait > 0 {
				// Another request for the address counted first; undo this one's counts.
				retryAfter = wait
				return errLimitTaken
			}
		}

		id, err := q.CreateEmailCode(ctx, db.CreateEmailCodeParams{TokenHash: hash, Email: email})
		if err != nil {
			return err
		}

		_, err = s.jobs.InsertTx(ctx, tx, jobs.SendSignInCodeArgs{CodeID: id}, nil)
		return err
	})
	if err != nil && !errors.Is(err, errLimitTaken) {
		return nil, fmt.Errorf("start an email-code sign-in: %w", err)
	}

	if retryAfter > 0 {
		return RequestEmailCode429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusTooManyRequests, tooManyCodesDetail),
			Headers: TooManyRequestsResponseHeaders{RetryAfter: new(int(retryAfter))},
		}}, nil
	}

	return RequestEmailCode202Response{Headers: RequestEmailCode202ResponseHeaders{SetCookie: new(s.cookies.EmailCode(token).String())}}, nil
}

// errLimitTaken rolls back a request whose address another request counted against at the same moment.
var errLimitTaken = errors.New("another request counted against the limit first")

// clientCodeRequestLimit is the limit every request for a code counts against: 30 times in 15 minutes per client.
func clientCodeRequestLimit(client string) db.HitRateLimitParams {
	return db.HitRateLimitParams{LimitKey: "email-code-requests:client:" + client, WindowSeconds: clientWindowSeconds, MaxHits: codeRequestsPerClient}
}

// addressCodeRequestLimits are the limits of the codes sent to an address: once a minute and five times an hour.
// The address is counted by its hash.
func addressCodeRequestLimits(email string) []db.HitRateLimitParams {
	address := addressKey(email)

	return []db.HitRateLimitParams{
		{LimitKey: "email-code-requests:minute:" + address, WindowSeconds: 60, MaxHits: codeRequestsPerAddressMinute},
		{LimitKey: "email-code-requests:hour:" + address, WindowSeconds: 3600, MaxHits: codeRequestsPerAddressHour},
	}
}

func addressKey(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return hex.EncodeToString(sum[:])
}

// SignInWithEmailCode signs in with the code typed in the browser that asked for it.
func (s *Server) SignInWithEmailCode(ctx context.Context, request SignInWithEmailCodeRequestObject) (SignInWithEmailCodeResponseObject, error) {
	if !s.emailCodesOn() {
		return SignInWithEmailCode503ApplicationProblemPlusJSONResponse{EmailSignInOffApplicationProblemPlusJSONResponse(problem(http.StatusServiceUnavailable, emailSignInOffDetail))}, nil
	}

	var typed string
	if request.Body != nil {
		typed = request.Body.Code
	}
	code, ok := normalizeCode(typed)
	if !ok {
		return SignInWithEmailCode400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, codeFormatDetail))}, nil
	}

	codeHash, ok := auth.EmailCodeFrom(ctx)
	if !ok {
		return SignInWithEmailCode410ApplicationProblemPlusJSONResponse(problem(http.StatusGone, codeGoneDetail)), nil
	}

	var previous []byte
	if session, ok := auth.SessionFrom(ctx); ok {
		previous = session.TokenHash
	}
	clientFailures := "email-code-failures:client:" + clientip.Key(clientip.From(ctx))
	token, sessionHash := auth.NewToken()

	var outcome string
	var retryAfter int32
	err := s.store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		wait, err := q.RateLimitWait(ctx, db.RateLimitWaitParams{LimitKey: clientFailures, WindowSeconds: clientWindowSeconds, MaxHits: codeFailuresPerClient})
		if err != nil || wait > 0 {
			outcome, retryAfter = "locked", wait
			return err
		}

		id, err := q.GetEmailCodeID(ctx, codeHash)
		if errors.Is(err, pgx.ErrNoRows) {
			outcome = "expired"
			return nil
		}
		if err != nil {
			return err
		}

		outcome, err = q.SignInWithEmailCode(ctx, db.SignInWithEmailCodeParams{
			TokenHash:           codeHash,
			Candidate:           auth.SignInCodeHMAC(s.emailCodeSecret, id, code),
			SessionHash:         sessionHash,
			PreviousSessionHash: previous,
		})
		if err != nil || outcome != "wrong" {
			return err
		}

		_, err = q.HitRateLimit(ctx, db.HitRateLimitParams{LimitKey: clientFailures, WindowSeconds: clientWindowSeconds, MaxHits: codeFailuresPerClient})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("sign in with an email code: %w", err)
	}

	switch outcome {
	case "signed-in":
		return SignInWithEmailCode204Response{Headers: SignInWithEmailCode204ResponseHeaders{SetCookie: new(s.cookies.Session(token).String())}}, nil
	case "wrong":
		return SignInWithEmailCode403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, wrongCodeDetail)), nil
	case "locked":
		wait := int(retryAfter)
		if wait == 0 {
			// The address's limit counts wrong codes per calendar day in UTC.
			wait = int(time.Until(time.Now().UTC().Truncate(24*time.Hour).Add(24*time.Hour)) / time.Second)
		}
		return SignInWithEmailCode429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusTooManyRequests, tooManyWrongDetail),
			Headers: TooManyRequestsResponseHeaders{RetryAfter: new(max(wait, 1))},
		}}, nil
	default:
		return SignInWithEmailCode410ApplicationProblemPlusJSONResponse(problem(http.StatusGone, codeGoneDetail)), nil
	}
}

// normalizeCode returns the digits of a typed code without the spaces and dashes people copy along with it, if
// they make a code of the right length and nothing else is in it.
func normalizeCode(typed string) (string, bool) {
	var digits strings.Builder
	for _, r := range typed {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case unicode.IsSpace(r), r == '-', r == '‐', r == '–', r == '—':
		default:
			return "", false
		}
	}

	code := digits.String()
	return code, len(code) == auth.SignInCodeLength
}

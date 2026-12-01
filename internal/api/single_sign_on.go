package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/clientip"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/oidc"
)

const (
	// singleSignOnStartsPerClient is how many sign-ins one client may start in 15 minutes; with the database's
	// cap of 10000 open sign-ins, it keeps one client from using them all up.
	singleSignOnStartsPerClient = 30
	// providerRetrySeconds is how long to wait after the identity provider could not be reached.
	providerRetrySeconds = 10

	singleSignOnOffDetail   = "This server is not set up for single sign-on. Sign in another way."
	providerDownDetail      = "The identity provider cannot be reached. Try again in a moment, or sign in another way."
	singleSignOnBusyDetail  = "Too many single sign-ins are in progress. Try again in a minute."
	singleSignOnLimitDetail = "Too many sign-ins were started. Try again later."

	maxReturnPathLength = 2048
)

// Why a sign-in with the identity provider did not sign anyone in, as the sign-in page gets it in its sso
// parameter.
const (
	ssoCancelled   = "cancelled"
	ssoExpired     = "expired"
	ssoFailed      = "failed"
	ssoUnavailable = "unavailable"
	ssoOutside     = "outside"
	ssoUnverified  = "unverified"
	ssoNoAccount   = "no-account"
	ssoDeactivated = "deactivated"
)

// singleSignOnFlow is what the server keeps of a sign-in with the identity provider until the provider sends
// the browser back.
type singleSignOnFlow struct {
	Nonce      string `json:"nonce"`
	Verifier   string `json:"verifier"`
	ReturnPath string `json:"returnPath"`
	// PreviousSession is the hash of the session the browser had when it started, which the new session
	// replaces. The provider's redirect back is a navigation from another site, so it carries no session cookie.
	PreviousSession []byte `json:"previousSession,omitempty"`
}

// StartSingleSignOn starts a sign-in with the identity provider and returns the provider's address for the
// browser. The browser keeps one token for all its sign-ins, so each of its tabs can have one open.
func (s *Server) StartSingleSignOn(ctx context.Context, request StartSingleSignOnRequestObject) (StartSingleSignOnResponseObject, error) {
	if s.singleSignOn == nil || s.auth == nil {
		return StartSingleSignOn503ApplicationProblemPlusJSONResponse{SingleSignOnUnavailableApplicationProblemPlusJSONResponse{
			Body: problem(http.StatusServiceUnavailable, singleSignOnOffDetail),
		}}, nil
	}

	returnPath := "/"
	if request.Body != nil && request.Body.Redirect != nil {
		returnPath = safeReturnPath(*request.Body.Redirect)
	}

	var retryAfter int32
	err := s.store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		var err error
		retryAfter, err = q.HitRateLimit(ctx, db.HitRateLimitParams{
			LimitKey:      "sso-starts:client:" + clientip.Key(clientip.From(ctx)),
			WindowSeconds: clientWindowSeconds,
			MaxHits:       singleSignOnStartsPerClient,
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("count a single sign-on start: %w", err)
	}
	if retryAfter > 0 {
		return StartSingleSignOn429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusTooManyRequests, singleSignOnLimitDetail),
			Headers: TooManyRequestsResponseHeaders{RetryAfter: new(int(retryAfter))},
		}}, nil
	}

	flow, err := s.singleSignOn.Start(ctx)
	if errors.Is(err, oidc.ErrUnavailable) || errors.Is(err, oidc.ErrMisconfigured) {
		s.logger.WarnContext(ctx, "the identity provider cannot be reached", "error", err)
		return StartSingleSignOn503ApplicationProblemPlusJSONResponse{SingleSignOnUnavailableApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusServiceUnavailable, providerDownDetail),
			Headers: SingleSignOnUnavailableResponseHeaders{RetryAfter: new(providerRetrySeconds)},
		}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("start a single sign-on: %w", err)
	}

	saved := singleSignOnFlow{Nonce: flow.Nonce, Verifier: flow.Verifier, ReturnPath: returnPath}
	if session, ok := auth.SessionFrom(ctx); ok {
		saved.PreviousSession = session.TokenHash
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return nil, fmt.Errorf("encode a single sign-on: %w", err)
	}

	token, ok := auth.SingleSignOnFrom(ctx)
	if !ok {
		token, _ = auth.NewToken()
	}
	_, err = s.auth.BeginOIDCFlow(ctx, db.BeginOIDCFlowParams{FlowHash: auth.SingleSignOnHash(token, flow.State), Data: data})
	if errors.Is(err, pgx.ErrNoRows) {
		if s.singleSignOnBusy.allow(time.Now()) {
			s.logger.WarnContext(ctx, "too many single sign-ins are open; refusing new ones until some expire")
		}
		return StartSingleSignOn503ApplicationProblemPlusJSONResponse{SingleSignOnUnavailableApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusServiceUnavailable, singleSignOnBusyDetail),
			Headers: SingleSignOnUnavailableResponseHeaders{RetryAfter: new(busyRetrySeconds)},
		}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store a single sign-on: %w", err)
	}

	return StartSingleSignOn200JSONResponse{
		Body:    SingleSignOnRedirect{Url: flow.AuthURL},
		Headers: StartSingleSignOn200ResponseHeaders{SetCookie: new(s.cookies.SingleSignOn(token).String())},
	}, nil
}

// FinishSingleSignOn is where the identity provider sends the browser back. It finishes the sign-in this
// browser started with the state the provider sent back, once, whatever the outcome, and sends the browser on:
// signed in, to the page it was going to, or to the sign-in page with the reason it was not. It answers every
// request with a redirect, as the browser is navigating, and logs what went wrong.
func (s *Server) FinishSingleSignOn(ctx context.Context, request FinishSingleSignOnRequestObject) (FinishSingleSignOnResponseObject, error) {
	if s.singleSignOn == nil || s.auth == nil {
		return toSignIn(ssoUnavailable, "/"), nil
	}

	token, ok := auth.SingleSignOnFrom(ctx)
	state := value(request.Params.State)
	if !ok || state == "" {
		s.logger.InfoContext(ctx, "single sign-on refused: no sign-in was started in this browser")
		return toSignIn(ssoExpired, "/"), nil
	}

	data, err := s.auth.TakeOIDCFlow(ctx, auth.SingleSignOnHash(token, state))
	if errors.Is(err, pgx.ErrNoRows) {
		s.logger.InfoContext(ctx, "single sign-on refused: the sign-in is unknown, used or expired")
		return toSignIn(ssoExpired, "/"), nil
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "single sign-on failed", "error", fmt.Errorf("take the sign-in: %w", err))
		return toSignIn(ssoFailed, "/"), nil
	}
	var flow singleSignOnFlow
	if err := json.Unmarshal(data, &flow); err != nil {
		s.logger.ErrorContext(ctx, "single sign-on failed", "error", fmt.Errorf("read the sign-in: %w", err))
		return toSignIn(ssoFailed, "/"), nil
	}
	back := flow.ReturnPath

	if providerError := value(request.Params.Error); providerError != "" {
		s.logger.InfoContext(ctx, "single sign-on refused by the identity provider", "provider_error", providerError)
		if providerError == "access_denied" {
			return toSignIn(ssoCancelled, back), nil
		}
		return toSignIn(ssoFailed, back), nil
	}
	if iss := value(request.Params.Iss); iss != "" && iss != s.singleSignOn.Issuer() {
		s.logger.WarnContext(ctx, "single sign-on refused: the answer names another issuer", "iss", iss)
		return toSignIn(ssoFailed, back), nil
	}

	account, err := s.singleSignOn.Finish(ctx, value(request.Params.Code), flow.Verifier, flow.Nonce)
	switch {
	case errors.Is(err, oidc.ErrUnavailable), errors.Is(err, oidc.ErrMisconfigured):
		s.logger.WarnContext(ctx, "the identity provider cannot be reached", "error", err)
		return toSignIn(ssoUnavailable, back), nil
	case errors.Is(err, oidc.ErrOutsideOrganization):
		s.logger.InfoContext(ctx, "single sign-on refused", "error", err)
		return toSignIn(ssoOutside, back), nil
	case err != nil:
		s.logger.InfoContext(ctx, "single sign-on refused", "error", err)
		return toSignIn(ssoFailed, back), nil
	}

	sessionToken, sessionHash := auth.NewToken()
	outcome, err := s.auth.StartOIDCSession(ctx, db.StartOIDCSessionParams{
		Issuer:              account.Issuer,
		Subject:             account.Subject,
		Email:               account.Email,
		EmailTrusted:        account.EmailTrusted,
		SessionHash:         sessionHash,
		PreviousSessionHash: flow.PreviousSession,
	})
	if err != nil {
		s.logger.ErrorContext(ctx, "single sign-on failed", "error", fmt.Errorf("start the session: %w", err))
		return toSignIn(ssoFailed, back), nil
	}

	switch outcome {
	case "signed-in":
		return FinishSingleSignOn303Response{Headers: FinishSingleSignOn303ResponseHeaders{
			Location:  back,
			SetCookie: new(s.cookies.Session(sessionToken).String()),
		}}, nil
	case "deactivated":
		s.logger.InfoContext(ctx, "single sign-on refused: the person is deactivated")
		return toSignIn(ssoDeactivated, back), nil
	case "untrusted":
		s.logger.InfoContext(ctx, "single sign-on refused: the identity provider does not vouch for the account's email, so it cannot be linked",
			"email_present", account.Email != "")
		return toSignIn(ssoUnverified, back), nil
	default:
		s.logger.InfoContext(ctx, "single sign-on refused: the account is not linked to anyone here", "outcome", outcome)
		return toSignIn(ssoNoAccount, back), nil
	}
}

// toSignIn sends the browser to the sign-in page, saying why with sso and keeping where it was going.
func toSignIn(reason, back string) FinishSingleSignOn303Response {
	query := url.Values{"sso": {reason}}
	if back != "/" {
		query.Set("redirect", back)
	}

	return FinishSingleSignOn303Response{Headers: FinishSingleSignOn303ResponseHeaders{Location: "/sign-in?" + query.Encode()}}
}

// safeReturnPath returns path if it is a path on this site, or else "/": a sign-in must never send the browser
// to another site, as "//elsewhere.example" or "/\elsewhere.example" would.
func safeReturnPath(path string) string {
	if len(path) > maxReturnPathLength || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.ContainsAny(path, `\`) || strings.ContainsFunc(path, unicode.IsControl) {
		return "/"
	}

	parsed, err := url.Parse(path)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
		return "/"
	}

	return path
}

func value(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

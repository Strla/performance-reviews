package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/clientip"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/passkey"
)

const (
	// maxPasskeys is how many passkeys a person may have: enough for every device and a spare security key.
	maxPasskeys = 20

	// busyRetrySeconds is how long to wait when too many passkey sign-ins are open; the oldest expire within
	// five minutes.
	busyRetrySeconds = 60

	// freshSignInSeconds is how recent a sign-in must be to add or delete a passkey: a session that someone else
	// got hold of for a moment, on an unlocked computer, cannot change how its person signs in.
	freshSignInSeconds = 10 * 60

	// passkeyStartsPerClient is how many passkey sign-ins one client may start in 15 minutes. The sign-in page
	// starts one when it opens and renews it every 4.5 minutes, so this leaves room for several tabs and retries,
	// while one client can no longer use up the open sign-ins that everyone shares.
	passkeyStartsPerClient = 60

	defaultPasskeyName = "Passkey"

	signInExpiredDetail     = "This passkey sign-in expired or was started in another browser. Try again."
	unknownPasskeyDetail    = "This passkey cannot sign in here: it may have been deleted, or its account deactivated."
	notVerifiedDetail       = "The passkey could not be verified. Try again."
	unreadableDetail        = "The browser's passkey response cannot be read."
	registrationGoneDetail  = "Adding this passkey took too long or was started elsewhere. Try again."
	alreadyRegisteredDetail = "This passkey is already registered."
	passkeyNotFoundDetail   = "You have no passkey with this ID."
)

var errPasskeysOff = errors.New("passkeys are not set up: the server has no relying party or no app_auth queries")

// StartPasskeySignIn starts a sign-in with any of the person's passkeys, and ties it to this browser with a
// cookie. The browser keeps one token for all its sign-ins, so each of its tabs can have one open.
func (s *Server) StartPasskeySignIn(ctx context.Context, _ StartPasskeySignInRequestObject) (StartPasskeySignInResponseObject, error) {
	if s.passkeys == nil || s.auth == nil {
		return nil, errPasskeysOff
	}

	var retryAfter int32
	err := s.store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		var err error
		retryAfter, err = q.HitRateLimit(ctx, db.HitRateLimitParams{
			LimitKey:      "passkey-starts:client:" + clientip.Key(clientip.From(ctx)),
			WindowSeconds: clientWindowSeconds,
			MaxHits:       passkeyStartsPerClient,
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("count a passkey sign-in start: %w", err)
	}
	if retryAfter > 0 {
		return StartPasskeySignIn429ApplicationProblemPlusJSONResponse{TooManyRequestsApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusTooManyRequests, "Too many passkey sign-ins were started. Try again later."),
			Headers: TooManyRequestsResponseHeaders{RetryAfter: new(int(retryAfter))},
		}}, nil
	}

	ceremony, err := s.passkeys.StartSignIn()
	if err != nil {
		return nil, err
	}

	token, ok := auth.PasskeySignInFrom(ctx)
	if !ok {
		token, _ = auth.NewToken()
	}
	_, err = s.auth.BeginPasskeySignIn(ctx, db.BeginPasskeySignInParams{
		CeremonyHash: auth.PasskeySignInHash(token, ceremony.Challenge),
		SessionData:  ceremony.State,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if s.passkeysBusy.allow(time.Now()) {
			s.logger.WarnContext(ctx, "too many passkey sign-ins are open; refusing new ones until some expire")
		}
		return StartPasskeySignIn503ApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusServiceUnavailable, "Too many passkey sign-ins are in progress. Try again in a minute."),
			Headers: StartPasskeySignIn503ResponseHeaders{RetryAfter: new(busyRetrySeconds)},
		}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("start a passkey sign-in: %w", err)
	}

	return StartPasskeySignIn200JSONResponse{
		Body:    PasskeyOptions{PublicKey: ceremony.PublicKey},
		Headers: StartPasskeySignIn200ResponseHeaders{SetCookie: new(s.cookies.PasskeySignIn(token).String())},
	}, nil
}

// SignInWithPasskey finishes the passkey sign-in this browser started with the challenge the passkey signed,
// and starts a session. The sign-in is used up whatever the outcome, so a response can never be tried twice.
func (s *Server) SignInWithPasskey(ctx context.Context, request SignInWithPasskeyRequestObject) (SignInWithPasskeyResponseObject, error) {
	if s.passkeys == nil || s.auth == nil {
		return nil, errPasskeysOff
	}
	if request.Body == nil || len(*request.Body) == 0 {
		return SignInWithPasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, unreadableDetail))}, nil
	}

	token, ok := auth.PasskeySignInFrom(ctx)
	if !ok {
		return SignInWithPasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, signInExpiredDetail)), nil
	}

	challenge, err := passkey.SignInChallenge(*request.Body)
	if err != nil {
		s.logger.InfoContext(ctx, "unreadable passkey sign-in", "error", err)
		return SignInWithPasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, unreadableDetail))}, nil
	}

	state, err := s.auth.TakePasskeySignIn(ctx, auth.PasskeySignInHash(token, challenge))
	if errors.Is(err, pgx.ErrNoRows) {
		return SignInWithPasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, signInExpiredDetail)), nil
	}
	if err != nil {
		return nil, fmt.Errorf("take the passkey sign-in: %w", err)
	}

	var known passkey.Stored
	credential, err := s.passkeys.FinishSignIn(state, *request.Body, func(id []byte) (passkey.Stored, error) {
		found, findErr := s.findPasskey(ctx, id)
		known = found
		return found, findErr
	})
	switch {
	case errors.Is(err, passkey.ErrUnreadable):
		s.logger.InfoContext(ctx, "unreadable passkey sign-in", "error", err)
		return SignInWithPasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, unreadableDetail))}, nil
	case errors.Is(err, passkey.ErrUnknownPasskey):
		s.logger.InfoContext(ctx, "sign-in with an unknown passkey")
		return SignInWithPasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, unknownPasskeyDetail)), nil
	case errors.Is(err, passkey.ErrNotVerified):
		s.logger.InfoContext(ctx, "passkey sign-in not verified", "error", err, "debug", passkey.DebugInfo(err))
		return SignInWithPasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, notVerifiedDetail)), nil
	case err != nil:
		return nil, fmt.Errorf("finish the passkey sign-in: %w", err)
	}

	token, sessionHash := auth.NewToken()
	var previous []byte
	if session, ok := auth.SessionFrom(ctx); ok {
		previous = session.TokenHash
	}

	personID, err := s.auth.StartPasskeySession(ctx, db.StartPasskeySessionParams{
		CredentialID:        credential.ID,
		SignCount:           int64(credential.SignCount),
		CloneWarning:        credential.CloneWarning,
		Flags:               int16(credential.Flags),
		SessionHash:         sessionHash,
		PreviousSessionHash: previous,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The passkey was deleted, or its person deactivated, while the browser was signing in.
		return SignInWithPasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, unknownPasskeyDetail)), nil
	}
	if err != nil {
		return nil, fmt.Errorf("start the passkey session: %w", err)
	}

	if credential.CloneWarning && !known.CloneWarning {
		// The authenticator's signature counter went backwards: two copies of the passkey may exist. The
		// sign-in still counts, as the WebAuthn specification leaves it to the site; passkeys that sync keep
		// their counter at 0 and never warn. The warning stays on the passkey, so it is logged once.
		s.logger.WarnContext(ctx, "passkey signature counter went backwards; the passkey may have been copied", "person_id", personID)
	}

	return SignInWithPasskey204Response{Headers: SignInWithPasskey204ResponseHeaders{SetCookie: new(s.cookies.Session(token).String())}}, nil
}

// findPasskey returns the stored passkey with id, or passkey.ErrUnknownPasskey when no active person has it.
func (s *Server) findPasskey(ctx context.Context, id []byte) (passkey.Stored, error) {
	row, err := s.auth.GetPasskeyForSignIn(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return passkey.Stored{}, passkey.ErrUnknownPasskey
	}
	if err != nil {
		return passkey.Stored{}, err
	}

	return passkey.Stored{
		ID:                row.CredentialID,
		PublicKey:         row.PublicKey,
		AAGUID:            row.Aaguid,
		SignCount:         uint32(row.SignCount), //nolint:gosec // G115: a CHECK keeps sign_count within uint32.
		CloneWarning:      row.CloneWarning,
		Flags:             byte(row.Flags), //nolint:gosec // G115: a CHECK keeps flags within a byte.
		Transports:        row.Transports,
		Attachment:        row.Attachment,
		AttestationType:   row.AttestationType,
		AttestationFormat: row.AttestationFormat,
		UserHandle:        row.UserHandle,
	}, nil
}

// StartPasskeyRegistration starts adding a passkey for the signed-in person.
func (s *Server) StartPasskeyRegistration(ctx context.Context, _ StartPasskeyRegistrationRequestObject) (StartPasskeyRegistrationResponseObject, error) {
	if s.passkeys == nil {
		return nil, errPasskeysOff
	}
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	var ceremony passkey.Ceremony
	var full, stale bool
	err = s.store.AsSession(ctx, session.TokenHash, pgx.ReadWrite, func(q *db.Queries) error {
		recent, err := q.SessionIsRecent(ctx, freshSignInSeconds)
		if err != nil || !recent {
			stale = !recent
			return err
		}

		userHandle, err := ensurePasskeyUser(ctx, q)
		if err != nil {
			return err
		}

		me, err := q.GetMe(ctx)
		if err != nil {
			return err
		}

		existing, err := q.ListPasskeyCredentialIDs(ctx)
		if err != nil {
			return err
		}
		if len(existing) >= maxPasskeys {
			full = true
			return nil
		}

		ceremony, err = s.passkeys.StartRegistration(passkey.Account{UserHandle: userHandle, Email: me.Email, Name: me.Name, Existing: existing})
		if err != nil {
			return err
		}

		_, err = q.BeginPasskeyRegistration(ctx, ceremony.State)
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return StartPasskeyRegistration401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	case err != nil:
		return nil, fmt.Errorf("start adding a passkey: %w", err)
	case stale:
		return StartPasskeyRegistration403ApplicationProblemPlusJSONResponse{SignInAgainApplicationProblemPlusJSONResponse(signInAgain())}, nil
	case full:
		return StartPasskeyRegistration409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, tooManyPasskeysDetail())), nil
	}

	return StartPasskeyRegistration200JSONResponse{PublicKey: ceremony.PublicKey}, nil
}

// CreatePasskey finishes adding the passkey this session started adding. The registration is used up whatever
// the outcome.
func (s *Server) CreatePasskey(ctx context.Context, request CreatePasskeyRequestObject) (CreatePasskeyResponseObject, error) {
	if s.passkeys == nil {
		return nil, errPasskeysOff
	}
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	name, invalid := validateNewPasskey(request.Body)
	if invalid != "" {
		return CreatePasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, invalid))}, nil
	}

	var created db.CreatePasskeyRow
	var gone, full, duplicate, stale bool
	var failed error
	err = s.store.AsSessionTx(ctx, session.TokenHash, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx) error {
		recent, err := q.SessionIsRecent(ctx, freshSignInSeconds)
		if err != nil || !recent {
			stale = !recent
			return err
		}

		state, err := q.TakePasskeyRegistration(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			gone = true
			return nil
		}
		if err != nil {
			return err
		}

		userHandle, err := ensurePasskeyUser(ctx, q)
		if err != nil {
			return err
		}

		credential, err := s.passkeys.FinishRegistration(userHandle, state, request.Body.Credential)
		if errors.Is(err, passkey.ErrUnreadable) || errors.Is(err, passkey.ErrNotVerified) {
			// Commit, so the registration is used up.
			failed = err
			return nil
		}
		if err != nil {
			return err
		}

		created, err = q.CreatePasskey(ctx, db.CreatePasskeyParams{
			Name:                      name,
			RpID:                      s.passkeys.ID(),
			CredentialID:              credential.ID,
			PublicKey:                 credential.PublicKey,
			Aaguid:                    credential.AAGUID,
			SignCount:                 int64(credential.SignCount),
			Flags:                     int16(credential.Flags),
			Transports:                credential.Transports,
			Attachment:                credential.Attachment,
			AttestationType:           credential.AttestationType,
			AttestationFormat:         credential.AttestationFormat,
			AttestationObject:         credential.AttestationObject,
			AttestationClientDataJson: credential.AttestationClientDataJSON,
			MaxPasskeys:               maxPasskeys,
		})
		if err == nil {
			return s.noticeTx(ctx, tx, session, jobs.PasskeyAdded, created.Name)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// Nothing was added: the person has as many passkeys as allowed, or the credential is registered
		// already. Either way the transaction commits, so the registration is used up.
		count, err := q.CountPasskeys(ctx)
		if err != nil {
			return err
		}
		full = count >= maxPasskeys
		duplicate = !full
		return nil
	})

	switch {
	case err != nil:
		return nil, fmt.Errorf("add a passkey: %w", err)
	case stale:
		return CreatePasskey403ApplicationProblemPlusJSONResponse(signInAgain()), nil
	case gone:
		return CreatePasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, registrationGoneDetail)), nil
	case errors.Is(failed, passkey.ErrUnreadable):
		s.logger.InfoContext(ctx, "unreadable new passkey", "error", failed)
		return CreatePasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, unreadableDetail))}, nil
	case failed != nil:
		s.logger.InfoContext(ctx, "new passkey not verified", "error", failed, "debug", passkey.DebugInfo(failed))
		return CreatePasskey403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, notVerifiedDetail)), nil
	case full:
		return CreatePasskey409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, tooManyPasskeysDetail())), nil
	case duplicate:
		return CreatePasskey409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, alreadyRegisteredDetail)), nil
	}

	return CreatePasskey201JSONResponse(toPasskey(passkeyRow(created))), nil
}

// ListPasskeys returns the signed-in person's passkeys, oldest first.
func (s *Server) ListPasskeys(ctx context.Context, _ ListPasskeysRequestObject) (ListPasskeysResponseObject, error) {
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	var rows []db.ListPasskeysRow
	err = s.store.AsSession(ctx, session.TokenHash, pgx.ReadOnly, func(q *db.Queries) error {
		var err error
		rows, err = q.ListPasskeys(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list passkeys: %w", err)
	}

	passkeys := make(ListPasskeys200JSONResponse, 0, len(rows))
	for _, row := range rows {
		passkeys = append(passkeys, toPasskey(row))
	}

	return passkeys, nil
}

// RenamePasskey renames one of the signed-in person's passkeys.
func (s *Server) RenamePasskey(ctx context.Context, request RenamePasskeyRequestObject) (RenamePasskeyResponseObject, error) {
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	if request.Body == nil {
		return RenamePasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, "The request has no body."))}, nil
	}
	name, invalid := validatePasskeyName(request.Body.Name)
	if invalid != "" {
		return RenamePasskey400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, invalid))}, nil
	}

	var renamed db.RenamePasskeyRow
	err = s.store.AsSession(ctx, session.TokenHash, pgx.ReadWrite, func(q *db.Queries) error {
		var err error
		renamed, err = q.RenamePasskey(ctx, db.RenamePasskeyParams{ID: request.PasskeyId, Name: name})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return RenamePasskey404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, passkeyNotFoundDetail))}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rename a passkey: %w", err)
	}

	return RenamePasskey200JSONResponse(toPasskey(passkeyRow(renamed))), nil
}

// DeletePasskey deletes one of the signed-in person's passkeys and signs them out on every other device.
func (s *Server) DeletePasskey(ctx context.Context, request DeletePasskeyRequestObject) (DeletePasskeyResponseObject, error) {
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	var stale bool
	err = s.store.AsSessionTx(ctx, session.TokenHash, pgx.ReadWrite, func(q *db.Queries, tx pgx.Tx) error {
		recent, err := q.SessionIsRecent(ctx, freshSignInSeconds)
		if err != nil || !recent {
			stale = !recent
			return err
		}

		name, err := q.DeletePasskey(ctx, request.PasskeyId)
		if err != nil {
			return err
		}

		// A device that signed in with the passkey must not stay signed in once the passkey is gone (OWASP
		// ASVS 5.0, 7.4.3); this session stays.
		if _, err := q.EndOtherSessions(ctx); err != nil {
			return err
		}

		return s.noticeTx(ctx, tx, session, jobs.PasskeyRemoved, name)
	})
	if stale {
		return DeletePasskey403ApplicationProblemPlusJSONResponse{SignInAgainApplicationProblemPlusJSONResponse(signInAgain())}, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return DeletePasskey404ApplicationProblemPlusJSONResponse{NotFoundApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, passkeyNotFoundDetail))}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("delete a passkey: %w", err)
	}

	return DeletePasskey204Response{}, nil
}

// signInAgain is the 403 for a change to how someone signs in, from a session older than freshSignInSeconds.
func signInAgain() Problem {
	p := problem(http.StatusForbidden, "Changing how you sign in needs a sign-in from the last 10 minutes. Sign in again, then try again.")
	p.Code = new(ProblemCodeSignInAgain)
	return p
}

// noticeTx adds, in tx, the job that emails session's person about a change to how they sign in, when the
// server sends email.
func (s *Server) noticeTx(ctx context.Context, tx pgx.Tx, session auth.Session, change, passkeyName string) error {
	if !s.emailCodesOn() {
		return nil
	}

	_, err := s.jobs.InsertTx(ctx, tx, jobs.SendSecurityNoticeArgs{
		PersonID: session.PersonID, Change: change, PasskeyName: passkeyName, At: time.Now(),
	}, nil)
	return err
}

// passkeyRow is the passkey every query that returns one selects.
type passkeyRow = db.ListPasskeysRow

func toPasskey(row passkeyRow) Passkey {
	return Passkey{Id: row.ID, Name: row.Name, Synced: row.Synced, CreatedAt: row.CreatedAt, LastUsedAt: row.LastUsedAt}
}

func tooManyPasskeysDetail() string {
	return fmt.Sprintf("You have %d passkeys, the most allowed. Delete one to add another.", maxPasskeys)
}

// validateNewPasskey returns the new passkey's name, trimmed or the default, or why the request is not valid.
func validateNewPasskey(body *NewPasskey) (string, string) {
	switch {
	case body == nil:
		return "", "The request has no body."
	case len(body.Credential) == 0:
		return "", unreadableDetail
	case body.Name == nil:
		return defaultPasskeyName, ""
	}

	return validatePasskeyName(*body.Name)
}

// validatePasskeyName returns name with surrounding spaces trimmed, or why it is not valid.
func validatePasskeyName(name string) (string, string) {
	name = strings.TrimSpace(name)
	switch {
	case !validLengthUpTo(name, maxPasskeyNameLength):
		return "", fmt.Sprintf("A passkey's name must have 1 to %d characters.", maxPasskeyNameLength)
	case !readable(name):
		return "", "The passkey's name contains a character that cannot be used, such as a control character."
	}

	return name, ""
}

// ensurePasskeyUser returns the current person's WebAuthn user handle, made on first use. Two statements, so the
// second sees a handle that a concurrent first registration stored while the first waited for it; returns
// pgx.ErrNoRows only without a current person.
func ensurePasskeyUser(ctx context.Context, q *db.Queries) ([]byte, error) {
	if err := q.CreatePasskeyUser(ctx, passkey.NewUserHandle()); err != nil {
		return nil, err
	}

	return q.GetPasskeyUserHandle(ctx)
}

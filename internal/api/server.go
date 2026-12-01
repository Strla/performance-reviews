package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/oidc"
	"github.com/strla/performance-reviews/internal/passkey"
)

const databasePingTimeout = 2 * time.Second

// Pinger reports whether the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Config is what a Server works with.
type Config struct {
	// Database answers the health check.
	Database Pinger
	// Store runs queries as the app_api role.
	Store *database.Store
	// Auth runs the steps of passkey sign-ins and single sign-ons as the app_auth role, the only role that may
	// start a session for a sign-in the server has verified.
	Auth *db.Queries
	// Passkeys runs the WebAuthn ceremonies; without it, the passkey operations fail.
	Passkeys *passkey.RelyingParty
	// Cookies makes the session, passkey, email-code and single sign-on cookies.
	Cookies auth.Cookies
	// Jobs adds background jobs inside a request's transaction; see jobs.NewInserter.
	Jobs *jobs.Client
	// EmailCodeSecret keys the HMACs of emailed sign-in codes. Without it, or without Jobs, the server offers
	// no sign-in codes.
	EmailCodeSecret []byte
	// SingleSignOn is the identity provider people may sign in with; nil when single sign-on is off.
	SingleSignOn *oidc.Provider
	// Logger receives what the operations log.
	Logger *slog.Logger
	// About is what the status page says about this server.
	About About
}

// Server implements the operations defined in api/openapi.yaml.
type Server struct {
	db              Pinger
	store           *database.Store
	auth            *db.Queries
	passkeys        *passkey.RelyingParty
	cookies         auth.Cookies
	jobs            *jobs.Client
	emailCodeSecret []byte
	singleSignOn    *oidc.Provider
	logger          *slog.Logger
	about           About

	// passkeysBusy and singleSignOnBusy keep the warning that every open sign-in is taken from flooding the log.
	passkeysBusy, singleSignOnBusy rareWarning
}

// rareWarning lets a warning be logged at most once a minute.
type rareWarning struct {
	last atomic.Int64
}

// allow reports whether the warning may be logged at now, and if so counts it as logged.
func (w *rareWarning) allow(now time.Time) bool {
	last := w.last.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < time.Minute {
		return false
	}

	return w.last.CompareAndSwap(last, now.UnixNano())
}

var _ StrictServerInterface = (*Server)(nil)

// NewServer returns a Server that works with config.
func NewServer(config Config) *Server {
	return &Server{
		db:              config.Database,
		store:           config.Store,
		auth:            config.Auth,
		passkeys:        config.Passkeys,
		cookies:         config.Cookies,
		jobs:            config.Jobs,
		emailCodeSecret: config.EmailCodeSecret,
		singleSignOn:    config.SingleSignOn,
		logger:          config.Logger,
		about:           config.About,
	}
}

// GetHealth reports the server as healthy only when the database answers in time.
func (s *Server) GetHealth(ctx context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, databasePingTimeout)
	defer cancel()

	if err := s.db.Ping(ctx); err != nil {
		s.logger.WarnContext(ctx, "database ping failed", "error", err)
		return GetHealth503JSONResponse{Status: HealthStatusUnavailable, Database: HealthDatabaseUnreachable}, nil
	}

	return GetHealth200JSONResponse{Status: HealthStatusOk, Database: HealthDatabaseOk}, nil
}

// CompleteSetup creates the organization and its first admin with a setup link, and signs the admin in.
func (s *Server) CompleteSetup(ctx context.Context, request CompleteSetupRequestObject) (CompleteSetupResponseObject, error) {
	setup, invalid := validateSetup(request.Body)
	if invalid != "" {
		return CompleteSetup400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, invalid))}, nil
	}

	cookie, err := s.signIn(ctx, func(q *db.Queries, sessionHash []byte) error {
		_, err := q.CompleteSetup(ctx, db.CompleteSetupParams{
			LinkHash:         auth.HashToken(setup.Token),
			OrganizationName: setup.OrganizationName,
			PersonName:       setup.Name,
			PersonEmail:      setup.Email,
			SessionHash:      sessionHash,
		})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CompleteSetup403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, "This setup link is invalid, used or expired, or setup is already done.")), nil
	}
	if err != nil {
		return nil, fmt.Errorf("complete setup: %w", err)
	}

	return CompleteSetup204Response{Headers: CompleteSetup204ResponseHeaders{SetCookie: &cookie}}, nil
}

// SignInWithLink signs a person in with a sign-in link.
func (s *Server) SignInWithLink(ctx context.Context, request SignInWithLinkRequestObject) (SignInWithLinkResponseObject, error) {
	if request.Body == nil || !validToken(request.Body.Token) {
		return SignInWithLink400ApplicationProblemPlusJSONResponse{BadRequestApplicationProblemPlusJSONResponse(problem(http.StatusBadRequest, badLinkDetail))}, nil
	}

	cookie, err := s.signIn(ctx, func(q *db.Queries, sessionHash []byte) error {
		_, err := q.SignInWithLink(ctx, db.SignInWithLinkParams{LinkHash: auth.HashToken(request.Body.Token), SessionHash: sessionHash})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SignInWithLink403ApplicationProblemPlusJSONResponse(problem(http.StatusForbidden, "This sign-in link is invalid, used or expired.")), nil
	}
	if err != nil {
		return nil, fmt.Errorf("sign in with a link: %w", err)
	}

	return SignInWithLink204Response{Headers: SignInWithLink204ResponseHeaders{SetCookie: &cookie}}, nil
}

// signIn starts a session with start, which gets the new session's token hash, and returns the cookie that
// holds it. It always starts a new session with a new token, so a cookie planted in the browser can never be
// signed in, and ends the session the browser had, if any; when start fails, nothing changes.
func (s *Server) signIn(ctx context.Context, start func(q *db.Queries, sessionHash []byte) error) (string, error) {
	token, hash := auth.NewToken()

	err := s.store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		if previous, ok := auth.SessionFrom(ctx); ok {
			if err := q.EndSession(ctx, previous.TokenHash); err != nil {
				return err
			}
		}

		return start(q, hash)
	})
	if err != nil {
		return "", err
	}

	return s.cookies.Session(token).String(), nil
}

// SignOut ends the request's session, if any, and removes the cookie.
func (s *Server) SignOut(ctx context.Context, _ SignOutRequestObject) (SignOutResponseObject, error) {
	if session, ok := auth.SessionFrom(ctx); ok {
		err := s.store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			return q.EndSession(ctx, session.TokenHash)
		})
		if err != nil {
			return nil, fmt.Errorf("end the session: %w", err)
		}
	}

	return SignOut204Response{Headers: SignOut204ResponseHeaders{SetCookie: new(s.cookies.Removal().String())}}, nil
}

// GetMe returns the signed-in person.
func (s *Server) GetMe(ctx context.Context, _ GetMeRequestObject) (GetMeResponseObject, error) {
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	var me db.GetMeRow
	err = s.store.AsSession(ctx, session.TokenHash, pgx.ReadOnly, func(q *db.Queries) error {
		var err error
		me, err = q.GetMe(ctx)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The session ended after the session middleware checked it.
		return GetMe401ApplicationProblemPlusJSONResponse{s.sessionEnded()}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get the signed-in person: %w", err)
	}

	return GetMe200JSONResponse{
		Id:               me.ID,
		Name:             me.Name,
		Email:            me.Email,
		Role:             MeRole(me.Role),
		OrganizationName: me.OrganizationName,
	}, nil
}

// SignOutOtherSessions ends the signed-in person's sessions on every other device.
func (s *Server) SignOutOtherSessions(ctx context.Context, _ SignOutOtherSessionsRequestObject) (SignOutOtherSessionsResponseObject, error) {
	session, err := signedIn(ctx)
	if err != nil {
		return nil, err
	}

	var ended int64
	err = s.store.AsSession(ctx, session.TokenHash, pgx.ReadWrite, func(q *db.Queries) error {
		var err error
		ended, err = q.EndOtherSessions(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("end the other sessions: %w", err)
	}

	return SignOutOtherSessions200JSONResponse{Ended: ended}, nil
}

// sessionEnded is the 401 for a session that ended after the session middleware checked it.
func (s *Server) sessionEnded() UnauthorizedApplicationProblemPlusJSONResponse {
	return UnauthorizedApplicationProblemPlusJSONResponse{
		Body:    problem(http.StatusUnauthorized, SessionEnded),
		Headers: UnauthorizedResponseHeaders{WWWAuthenticate: new(SessionChallenge), SetCookie: new(s.cookies.Removal().String())},
	}
}

// signedIn returns the request's checked session. Operations that need a session get one from the session
// middleware, so its absence is a bug in the server.
func signedIn(ctx context.Context) (auth.Session, error) {
	session, ok := auth.SessionFrom(ctx)
	if !ok || session.PersonID == uuid.Nil() {
		return auth.Session{}, errors.New("an operation that needs a session ran without a checked one")
	}

	return session, nil
}

// problem returns problem details whose type is "about:blank", so the status code says what kind of problem
// it is and detail explains this occurrence.
func problem(status int, detail string) Problem {
	return Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Detail: &detail}
}

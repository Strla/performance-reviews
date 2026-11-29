package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
)

const databasePingTimeout = 2 * time.Second

// Pinger reports whether the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Server implements the operations defined in api/openapi.yaml.
type Server struct {
	db      Pinger
	store   *database.Store
	cookies auth.Cookies
	logger  *slog.Logger
}

var _ StrictServerInterface = (*Server)(nil)

// NewServer returns a Server that checks db for health, runs its queries through store, sets session cookies
// made by cookies and logs to logger.
func NewServer(db Pinger, store *database.Store, cookies auth.Cookies, logger *slog.Logger) *Server {
	return &Server{db: db, store: store, cookies: cookies, logger: logger}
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

	removal := s.cookies.Removal().String()
	return SignOut204Response{Headers: SignOut204ResponseHeaders{SetCookie: &removal}}, nil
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
		challenge, removal := SessionChallenge, s.cookies.Removal().String()
		return GetMe401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse{
			Body:    problem(http.StatusUnauthorized, SessionEnded),
			Headers: UnauthorizedResponseHeaders{WWWAuthenticate: &challenge, SetCookie: &removal},
		}}, nil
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

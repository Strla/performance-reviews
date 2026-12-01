package httpserver

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
)

// sessions passes the session cookie of each API operation to the handler as an auth.Session, the passkey
// sign-in and single sign-on cookies as their tokens, and the email-code cookie as its token's hash. For
// operations that need a signed-in person, those the contract does not exempt with "security: []", it first
// checks the session in the database and answers 401 without one, and then asks the browser to drop a cookie
// whose session has ended.
func sessions(store *database.Store, cookies auth.Cookies, logger *slog.Logger) api.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			_, needsSession := ctx.Value(api.SessionScopes).([]string)

			if token, ok := cookies.PasskeySignInToken(r); ok {
				ctx = auth.WithPasskeySignIn(ctx, token)
				r = r.WithContext(ctx)
			}
			if token, ok := cookies.SingleSignOnToken(r); ok {
				ctx = auth.WithSingleSignOn(ctx, token)
				r = r.WithContext(ctx)
			}
			if token, ok := cookies.EmailCodeToken(r); ok {
				ctx = auth.WithEmailCode(ctx, auth.HashToken(token))
				r = r.WithContext(ctx)
			}

			token, ok := cookies.Token(r)
			if !ok {
				if needsSession {
					w.Header().Set("WWW-Authenticate", api.SessionChallenge)
					writeProblem(w, http.StatusUnauthorized, api.NotSignedIn)
					return
				}

				next.ServeHTTP(w, r)
				return
			}

			session := auth.Session{TokenHash: auth.HashToken(token)}
			if needsSession {
				err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
					var err error
					session.PersonID, err = q.TouchSession(ctx, session.TokenHash)
					return err
				})
				if errors.Is(err, pgx.ErrNoRows) {
					http.SetCookie(w, cookies.Removal())
					w.Header().Set("WWW-Authenticate", api.SessionChallenge)
					writeProblem(w, http.StatusUnauthorized, api.SessionEnded)
					return
				}
				if err != nil {
					internalErrorHandler(logger)(w, r, fmt.Errorf("check the session: %w", err))
					return
				}
			}

			next.ServeHTTP(w, r.WithContext(auth.WithSession(ctx, session)))
		})
	}
}

// newCrossOriginCheck returns middleware that answers 403 to requests that change data and come from another
// site's page, judged by the browser's Sec-Fetch-Site header, or by Origin against Host in older browsers. The
// SameSite=Strict session cookie already keeps such requests from being signed in; this also covers the steps
// that need no session, such as signing in, so another site cannot sign a visitor in to an account of its
// choosing. appURL's origin is trusted, so an older browser's request still passes behind a proxy that
// rewrites the Host header, as nginx does by default.
func newCrossOriginCheck(logger *slog.Logger, appURL *url.URL) (func(http.Handler) http.Handler, error) {
	protection := http.NewCrossOriginProtection()
	if err := protection.AddTrustedOrigin(appURL.Scheme + "://" + appURL.Host); err != nil {
		return nil, err
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := protection.Check(r); err != nil {
				logger.WarnContext(r.Context(), "cross-origin request rejected", "method", r.Method, "path", r.URL.Path,
					"origin", r.Header.Get("Origin"), "sec_fetch_site", r.Header.Get("Sec-Fetch-Site"))
				writeProblem(w, http.StatusForbidden, "Requests that change data must come from the app's own pages.")
				return
			}

			next.ServeHTTP(w, r)
		})
	}, nil
}

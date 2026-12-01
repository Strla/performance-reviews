// Package httpserver wires the API, the embedded frontend, security headers and request logging into one handler.
package httpserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/clientip"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/oidc"
	"github.com/strla/performance-reviews/internal/passkey"
)

// HealthPath is the API route that reports whether the server and its database are healthy.
const HealthPath = "/api/health"

const (
	maxRequestBodyBytes   = 1 << 20
	contentSecurityPolicy = "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

// Config is what the root handler serves.
type Config struct {
	// AppURL is the address people open the app at; it is required. Over HTTPS every response asks browsers to
	// use HTTPS only (HSTS); the cross-origin check trusts its origin, also behind a proxy that changes the Host
	// header; and passkeys belong to its host name.
	AppURL *url.URL
	// Database answers the health check.
	Database api.Pinger
	// Store runs the API's queries.
	Store *database.Store
	// Auth runs the steps of passkey sign-ins and single sign-ons as the app_auth role.
	Auth *db.Queries
	// Cookies makes the session cookie for the address the app is served at.
	Cookies auth.Cookies
	// Jobs adds background jobs inside a request's transaction.
	Jobs *jobs.Client
	// EmailCodeSecret keys the HMACs of emailed sign-in codes; nil when the server sends no email.
	EmailCodeSecret []byte
	// SingleSignOn is the identity provider people may sign in with; nil when single sign-on is off.
	SingleSignOn *oidc.Provider
	// TrustedProxies are the reverse proxies whose X-Forwarded-For tells a request's client address.
	TrustedProxies []netip.Prefix
	// Frontend is the built frontend.
	Frontend fs.FS
	// Logger receives the access log and the errors of requests.
	Logger *slog.Logger
	// About is what the admins' status page says about this server.
	About api.About
}

// New returns the app's root handler: the API under /api/ and the frontend everywhere else.
func New(config Config) (http.Handler, error) {
	if config.AppURL == nil {
		return nil, errors.New("the app's address (AppURL) is required")
	}
	logger := config.Logger

	crossOrigin, err := newCrossOriginCheck(logger, config.AppURL)
	if err != nil {
		return nil, fmt.Errorf("set up the cross-origin check: %w", err)
	}

	passkeys, err := passkey.NewRelyingParty(config.AppURL)
	if err != nil {
		return nil, err
	}

	apiMux := http.NewServeMux()
	server := api.NewServer(api.Config{
		Database:        config.Database,
		Store:           config.Store,
		Auth:            config.Auth,
		Passkeys:        passkeys,
		Cookies:         config.Cookies,
		Jobs:            config.Jobs,
		EmailCodeSecret: config.EmailCodeSecret,
		SingleSignOn:    config.SingleSignOn,
		Logger:          logger,
		About:           config.About,
	})
	strictHandler := api.NewStrictHandlerWithOptions(server, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  badRequestHandler(logger),
		ResponseErrorHandlerFunc: internalErrorHandler(logger),
	})
	api.HandlerWithOptions(strictHandler, api.StdHTTPServerOptions{
		BaseRouter:       apiMux,
		Middlewares:      []api.MiddlewareFunc{sessions(config.Store, config.Cookies, logger)},
		ErrorHandlerFunc: badRequestHandler(logger),
	})

	site := http.NewServeMux()
	site.Handle("GET /", frontendHandler(config.Frontend))

	root := http.NewServeMux()
	root.Handle("/api/", crossOrigin(withClientIP(clientip.NewResolver(config.TrustedProxies, logger), withDeadline(apiRoutes(apiMux)))))
	root.Handle("/", site)

	return withMiddleware(logger, config.AppURL.Scheme == "https", root), nil
}

// withMiddleware wraps every response. The body limit wraps net/http's own ResponseWriter, so an oversized
// body can also close the connection, and panics are recovered inside the headers and the access log.
func withMiddleware(logger *slog.Logger, https bool, handler http.Handler) http.Handler {
	return limitRequestBodies(logRequests(logger, setSecurityHeaders(https, recoverPanics(logger, handler))))
}

func setSecurityHeaders(https bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		if https {
			// A year, without includeSubDomains: the app does not speak for the domain's other hosts.
			header.Set("Strict-Transport-Security", "max-age=31536000")
		}
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")

		// No cache, private or shared, may keep an API response, errors included.
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			header.Set("Cache-Control", "no-store")
		}

		next.ServeHTTP(w, r)
	})
}

// requestTimeout is how long an API request may take before its context is cancelled: database queries, waits
// for a pooled connection and calls to the identity provider then stop, well before the server's 60-second
// write timeout. Postgres's own statement and transaction timeouts start only once a connection is in hand.
const requestTimeout = 30 * time.Second

// withDeadline cancels each request's context after requestTimeout.
func withDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// withClientIP puts each request's client address in its context, for limits per client.
func withClientIP(resolver clientip.Resolver, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(clientip.With(r.Context(), resolver.Of(r))))
	})
}

func limitRequestBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

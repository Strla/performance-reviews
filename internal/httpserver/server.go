// Package httpserver wires the API, the embedded frontend, security headers and request logging into one handler.
package httpserver

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/db"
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
	// AppURL is the address people open the app at. Over HTTPS every response asks browsers to use HTTPS only
	// (HSTS), and the cross-origin check trusts its origin, also behind a proxy that changes the Host header.
	AppURL *url.URL
	// Database answers the health check.
	Database api.Pinger
	// Store runs the API's queries.
	Store *database.Store
	// Auth runs the steps of a passkey sign-in as the app_auth role.
	Auth *db.Queries
	// Cookies makes the session cookie for the address the app is served at.
	Cookies auth.Cookies
	// Frontend is the built frontend.
	Frontend fs.FS
	// Logger receives the access log and the errors of requests.
	Logger *slog.Logger
}

// New returns the app's root handler: the API under /api/ and the frontend everywhere else.
func New(config Config) (http.Handler, error) {
	logger := config.Logger

	crossOrigin, err := newCrossOriginCheck(logger, config.AppURL)
	if err != nil {
		return nil, fmt.Errorf("set up the cross-origin check: %w", err)
	}

	// Passkeys need the address people open the app at; tests that serve no passkeys leave it out.
	var passkeys *passkey.RelyingParty
	if config.AppURL != nil {
		passkeys, err = passkey.NewRelyingParty(config.AppURL)
		if err != nil {
			return nil, err
		}
	}

	apiMux := http.NewServeMux()
	server := api.NewServer(api.Config{
		Database: config.Database,
		Store:    config.Store,
		Auth:     config.Auth,
		Passkeys: passkeys,
		Cookies:  config.Cookies,
		Logger:   logger,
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
	root.Handle("/api/", crossOrigin(apiRoutes(apiMux)))
	root.Handle("/", site)

	https := config.AppURL != nil && config.AppURL.Scheme == "https"
	return withMiddleware(logger, https, root), nil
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

func limitRequestBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

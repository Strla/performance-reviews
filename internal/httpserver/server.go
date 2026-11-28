// Package httpserver wires the API, the embedded frontend, security headers and request logging into one handler.
package httpserver

import (
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/strla/performance-reviews/internal/api"
)

// HealthPath is the API route that reports whether the server and its database are healthy.
const HealthPath = "/api/health"

const (
	maxRequestBodyBytes   = 1 << 20
	contentSecurityPolicy = "default-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

// New returns the app's root handler: the API under /api/ and the frontend everywhere else.
func New(db api.Pinger, frontend fs.FS, logger *slog.Logger) http.Handler {
	apiMux := http.NewServeMux()
	strictHandler := api.NewStrictHandlerWithOptions(api.NewServer(db, logger), nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  badRequestHandler(logger),
		ResponseErrorHandlerFunc: internalErrorHandler(logger),
	})
	api.HandlerWithOptions(strictHandler, api.StdHTTPServerOptions{
		BaseRouter:       apiMux,
		ErrorHandlerFunc: badRequestHandler(logger),
	})

	site := http.NewServeMux()
	site.Handle("GET /", frontendHandler(frontend))

	root := http.NewServeMux()
	root.Handle("/api/", apiRoutes(apiMux))
	root.Handle("/", site)

	return withMiddleware(logger, root)
}

// withMiddleware wraps every response. The body limit wraps net/http's own ResponseWriter, so an oversized
// body can also close the connection, and panics are recovered inside the headers and the access log.
func withMiddleware(logger *slog.Logger, handler http.Handler) http.Handler {
	return limitRequestBodies(logRequests(logger, setSecurityHeaders(recoverPanics(logger, handler))))
}

func setSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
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

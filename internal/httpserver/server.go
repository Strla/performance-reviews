// Package httpserver wires the API, the embedded frontend, security headers and request logging into one handler.
package httpserver

import (
	"io/fs"
	"log/slog"
	"net/http"
	"time"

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
	mux := http.NewServeMux()

	strictHandler := api.NewStrictHandlerWithOptions(api.NewServer(db), nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  badRequestHandler(logger),
		ResponseErrorHandlerFunc: internalErrorHandler(logger),
	})
	api.HandlerWithOptions(strictHandler, api.StdHTTPServerOptions{
		BaseRouter:       mux,
		ErrorHandlerFunc: badRequestHandler(logger),
	})

	mux.HandleFunc("GET /api/", apiNotFound)
	mux.Handle("GET /", frontendHandler(frontend))

	return logRequests(logger, setSecurityHeaders(limitRequestBodies(mux)))
}

func setSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", contentSecurityPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")

		next.ServeHTTP(w, r)
	})
}

func limitRequestBodies(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(recorder, r)

		level := slog.LevelInfo
		if r.URL.Path == HealthPath && recorder.status == http.StatusOK {
			level = slog.LevelDebug
		}

		logger.Log(r.Context(), level, "request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
		)
	})
}

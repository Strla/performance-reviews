// Package httpserver wires the API, the embedded frontend and request logging into one handler.
package httpserver

import (
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/strla/performance-reviews/internal/api"
)

// New returns the app's root handler: the API under /api/ and the frontend everywhere else.
func New(db api.Pinger, frontend fs.FS, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	api.HandlerFromMux(api.NewStrictHandler(api.NewServer(db), nil), mux)
	mux.Handle("/api/", http.NotFoundHandler())
	mux.Handle("/", frontendHandler(frontend))

	return logRequests(logger, mux)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(recorder, r)

		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"duration", time.Since(start),
		)
	})
}

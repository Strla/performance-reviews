package httpserver

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"time"
)

// statusRecorder remembers the first final status a handler sends, so the access log reports what the client got.
type statusRecorder struct {
	http.ResponseWriter
	status int // 0 until the response header is sent
}

func (r *statusRecorder) WriteHeader(status int) {
	r.ResponseWriter.WriteHeader(status)

	if r.status == 0 && (status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		r.status = status
	}
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}

	return r.ResponseWriter.Write(b)
}

// FlushError keeps http.ResponseController's Flush working and notes the implicit 200 a flush sends.
func (r *statusRecorder) FlushError() error {
	if r.status == 0 {
		r.status = http.StatusOK
	}

	return http.NewResponseController(r.ResponseWriter).Flush()
}

// HeaderWritten reports whether the response header has been sent.
func (r *statusRecorder) HeaderWritten() bool {
	return r.status != 0
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// headerWritten reports whether w's response header has been sent, following Unwrap like http.ResponseController.
func headerWritten(w http.ResponseWriter) bool {
	for {
		switch writer := w.(type) {
		case interface{ HeaderWritten() bool }:
			return writer.HeaderWritten()
		case interface{ Unwrap() http.ResponseWriter }:
			w = writer.Unwrap()
		default:
			return false
		}
	}
}

// patternKey holds where a router further in writes the route pattern it matched, for the access log: the API's
// router serves a copy of the request (withClientIP adds to its context), so the pattern it sets on that copy
// never reaches the request logRequests holds.
type patternKey struct{}

// recordPattern tells the access log the route pattern that served the request in ctx.
func recordPattern(ctx context.Context, pattern string) {
	if holder, ok := ctx.Value(patternKey{}).(*string); ok {
		*holder = pattern
	}
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		completed := false
		matched := new(string)
		r = r.WithContext(context.WithValue(r.Context(), patternKey{}, matched))

		// Deferred so requests aborted by a panic, such as http.ErrAbortHandler, are logged too.
		defer func() {
			status := recorder.status
			if status == 0 && completed {
				status = http.StatusOK
			}

			level := slog.LevelInfo
			if r.URL.Path == HealthPath && status == http.StatusOK {
				level = slog.LevelDebug
			}

			attrs := []any{
				"method", r.Method,
				"path", r.URL.Path,
				// The address the connection came from: behind a reverse proxy, the proxy's.
				"remote_addr", r.RemoteAddr,
				"pattern", cmp.Or(*matched, r.Pattern),
				"status", status,
				"duration_ms", float64(time.Since(start).Microseconds()) / 1000,
			}
			if !completed {
				attrs = append(attrs, "aborted", true)
			}

			logger.Log(r.Context(), level, "request", attrs...)
		}()

		next.ServeHTTP(recorder, r)
		completed = true
	})
}

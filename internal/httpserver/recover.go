package httpserver

import (
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"runtime/debug"
)

// recoverPanics answers a panicking handler with a 500 problem if nothing has been sent yet.
// If part of the response is already out, it aborts the response so the client cannot mistake it for a complete one.
func recoverPanics(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outerHeaders := w.Header().Clone()

		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}

			if err, ok := recovered.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(recovered)
			}

			logger.ErrorContext(r.Context(), "panic serving request",
				"method", r.Method,
				"path", r.URL.Path,
				"panic", recovered,
				"stack", string(debug.Stack()),
			)

			if headerWritten(w) {
				panic(http.ErrAbortHandler)
			}

			header := w.Header()
			clear(header)
			maps.Copy(header, outerHeaders)
			writeProblem(w, http.StatusInternalServerError, internalErrorDetail)
		}()

		next.ServeHTTP(w, r)
	})
}

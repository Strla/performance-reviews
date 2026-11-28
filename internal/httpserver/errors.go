package httpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/strla/performance-reviews/internal/api"
)

const (
	problemContentType = "application/problem+json"
	blankProblemType   = "about:blank"

	internalErrorDetail = "Something went wrong on the server."
	apiNotFoundDetail   = "No API route matches this path."
)

type errorHandler func(w http.ResponseWriter, r *http.Request, err error)

// writeProblem writes an RFC 9457 problem details response whose type is "about:blank",
// so its title is the status phrase and the detail explains this occurrence.
func writeProblem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", problemContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Problem{
		Type:   blankProblemType,
		Title:  http.StatusText(status),
		Status: status,
		Detail: &detail,
	})
}

func badRequestHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Info("bad request", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusBadRequest, err.Error())
	}
}

func internalErrorHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusInternalServerError, internalErrorDetail)
	}
}

func apiNotFound(w http.ResponseWriter, _ *http.Request) {
	writeProblem(w, http.StatusNotFound, apiNotFoundDetail)
}

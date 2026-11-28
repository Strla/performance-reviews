package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/strla/performance-reviews/internal/api"
)

const (
	problemContentType = "application/problem+json"
	blankProblemType   = "about:blank"

	internalErrorDetail = "Something went wrong on the server."
)

type errorHandler func(w http.ResponseWriter, r *http.Request, err error)

// writeProblem writes an RFC 9457 problem details response whose type is "about:blank",
// so its title is the status phrase and the detail explains this occurrence.
func writeProblem(w http.ResponseWriter, status int, detail string) {
	header := w.Header()
	header.Del("Content-Length")
	header.Set("Content-Type", problemContentType)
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
		if tooLarge, ok := errors.AsType[*http.MaxBytesError](err); ok {
			logger.Info("request body too large", "method", r.Method, "path", r.URL.Path, "limit", tooLarge.Limit)
			writeProblem(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("The request body must not exceed %d bytes.", tooLarge.Limit))
			return
		}

		logger.Info("bad request", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusBadRequest, err.Error())
	}
}

func internalErrorHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if headerWritten(w) {
			logger.Error("response failed after its header was sent", "method", r.Method, "path", r.URL.Path, "error", err)
			return
		}

		logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusInternalServerError, internalErrorDetail)
	}
}

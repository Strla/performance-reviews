package httpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/strla/performance-reviews/internal/api"
)

const (
	internalErrorMessage = "Something went wrong on the server."
	apiNotFoundMessage   = "No API route matches this path."
)

type errorHandler func(w http.ResponseWriter, r *http.Request, err error)

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Error{Message: message})
}

func badRequestHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Info("bad request", "method", r.Method, "path", r.URL.Path, "error", err)
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func internalErrorHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, internalErrorMessage)
	}
}

func apiNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, apiNotFoundMessage)
}

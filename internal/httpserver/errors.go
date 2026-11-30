package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
			logger.InfoContext(r.Context(), "request body too large", "method", r.Method, "path", r.URL.Path, "limit", tooLarge.Limit)
			writeProblem(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("The request body must not exceed %d bytes.", tooLarge.Limit))
			return
		}

		logger.InfoContext(r.Context(), "bad request", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusBadRequest, badRequestDetail(err))
	}
}

// badRequestDetail says what is wrong with a request the generated code could not read, in terms the client
// can act on. The decoder's own message names Go types and fields, which is debugging information (RFC 9457,
// 3.1.4), so it goes only to the log.
func badRequestDetail(err error) string {
	if typeError, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && typeError.Field != "" {
		return fmt.Sprintf("The field %q has the wrong type.", typeError.Field)
	}
	if param, ok := errors.AsType[*api.InvalidParamFormatError](err); ok {
		return fmt.Sprintf("The %s in the address is not valid.", param.ParamName)
	}

	_, syntax := errors.AsType[*json.SyntaxError](err)
	_, wrongType := errors.AsType[*json.UnmarshalTypeError](err)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), syntax, wrongType:
		return "The request body must be a JSON object, as the API describes."
	default:
		return "The request is not valid."
	}
}

func internalErrorHandler(logger *slog.Logger) errorHandler {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if headerWritten(w) {
			logger.ErrorContext(r.Context(), "response failed after its header was sent", "method", r.Method, "path", r.URL.Path, "error", err)
			return
		}

		logger.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeProblem(w, http.StatusInternalServerError, internalErrorDetail)
	}
}

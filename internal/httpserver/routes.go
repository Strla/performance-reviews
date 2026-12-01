package httpserver

import (
	"fmt"
	"net/http"
)

const apiNotFoundDetail = "No API route matches this path."

// apiRoutes serves the API mux and answers requests that match no API route with problem details:
// 405 with the mux's own Allow header when the path exists for other methods, 404 otherwise.
func apiRoutes(apiMux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, pattern := apiMux.Handler(r)
		recordPattern(r.Context(), pattern)
		if pattern == "" {
			probe := &headerProbe{header: http.Header{}}
			handler.ServeHTTP(probe, r)

			switch probe.status {
			case http.StatusMethodNotAllowed:
				w.Header().Set("Allow", probe.header.Get("Allow"))
				writeProblem(w, http.StatusMethodNotAllowed, fmt.Sprintf("This API route does not support the %s method.", r.Method))
				return
			case http.StatusNotFound:
				writeProblem(w, http.StatusNotFound, apiNotFoundDetail)
				return
			}
		}

		apiMux.ServeHTTP(w, r)
	})
}

// headerProbe records what ServeMux's own 404 or 405 handler would send, and discards the body.
type headerProbe struct {
	header http.Header
	status int
}

func (p *headerProbe) Header() http.Header {
	return p.header
}

func (p *headerProbe) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

func (p *headerProbe) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}

	return len(b), nil
}

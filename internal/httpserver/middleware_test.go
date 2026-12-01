package httpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// logBuffer collects JSON log lines from server goroutines and is safe to read from the test.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *logBuffer) records(t *testing.T) []map[string]any {
	t.Helper()

	b.mu.Lock()
	defer b.mu.Unlock()

	var records []map[string]any
	for line := range strings.Lines(b.buf.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		records = append(records, record)
	}

	return records
}

func (b *logBuffer) find(t *testing.T, msg string) map[string]any {
	t.Helper()

	for _, record := range b.records(t) {
		if record["msg"] == msg {
			return record
		}
	}

	return nil
}

// newMiddlewareServer serves handler behind the middleware chain New uses.
func newMiddlewareServer(t *testing.T, handler http.Handler) (*httptest.Server, *logBuffer) {
	t.Helper()

	logs := &logBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	server := httptest.NewServer(withMiddleware(logger, false, handler))
	t.Cleanup(server.Close)

	return server, logs
}

func doRequest(t *testing.T, method, url string, body io.Reader) (*http.Response, error) {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}

	return http.DefaultClient.Do(request)
}

func closeBody(t *testing.T, response *http.Response) {
	t.Helper()

	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
}

func TestRecoverPanics(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /before", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		panic("broken before writing")
	})
	mux.HandleFunc("GET /after", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		_ = http.NewResponseController(w).Flush()
		panic("broken after writing")
	})
	mux.HandleFunc("GET /abort", func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	mux.HandleFunc("GET /api/broken", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		panic("broken API handler")
	})

	t.Run("before writing answers with a 500 problem", func(t *testing.T) {
		server, logs := newMiddlewareServer(t, mux)

		response, err := doRequest(t, http.MethodGet, server.URL+"/before", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer closeBody(t, response)

		if response.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusInternalServerError)
		}
		if contentType := response.Header.Get("Content-Type"); contentType != problemContentType {
			t.Errorf("Content-Type = %q, want %q", contentType, problemContentType)
		}
		if csp := response.Header.Get("Content-Security-Policy"); csp != contentSecurityPolicy {
			t.Errorf("Content-Security-Policy = %q, want the security headers kept", csp)
		}
		if cacheControl := response.Header.Get("Cache-Control"); cacheControl != "" {
			t.Errorf("Cache-Control = %q, want the handler's headers dropped", cacheControl)
		}

		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), internalErrorDetail) || strings.Contains(string(body), "broken") {
			t.Errorf("body = %q, want the generic detail without the panic value", body)
		}

		panicLog := logs.find(t, "panic serving request")
		if panicLog == nil || panicLog["panic"] != "broken before writing" || !strings.Contains(panicLog["stack"].(string), "TestRecoverPanics") {
			t.Errorf("panic log = %v, want the panic value and a stack with the handler", panicLog)
		}
		if access := logs.find(t, "request"); access == nil || access["status"] != float64(http.StatusInternalServerError) {
			t.Errorf("access log = %v, want status 500", access)
		}
	})

	t.Run("after writing aborts the response", func(t *testing.T) {
		server, logs := newMiddlewareServer(t, mux)

		response, err := doRequest(t, http.MethodGet, server.URL+"/after", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer closeBody(t, response)

		if _, err := io.ReadAll(response.Body); err == nil {
			t.Error("reading the body succeeded, want an error so the partial body cannot look complete")
		}

		if logs.find(t, "panic serving request") == nil {
			t.Error("the panic was not logged")
		}
		if access := logs.find(t, "request"); access == nil || access["status"] != float64(http.StatusOK) || access["aborted"] != true {
			t.Errorf("access log = %v, want status 200 and aborted", access)
		}
	})

	t.Run("an API panic keeps the API's no-store", func(t *testing.T) {
		server, _ := newMiddlewareServer(t, mux)

		response, err := doRequest(t, http.MethodGet, server.URL+"/api/broken", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer closeBody(t, response)

		if response.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusInternalServerError)
		}
		if cacheControl := response.Header.Get("Cache-Control"); cacheControl != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", cacheControl)
		}
	})

	t.Run("ErrAbortHandler passes through without a panic log", func(t *testing.T) {
		server, logs := newMiddlewareServer(t, mux)

		response, err := doRequest(t, http.MethodGet, server.URL+"/abort", nil)
		if err == nil {
			closeBody(t, response)
			t.Fatal("the request succeeded, want the connection aborted")
		}

		if logs.find(t, "panic serving request") != nil {
			t.Error("a deliberate abort was logged as a panic")
		}
		if access := logs.find(t, "request"); access == nil || access["aborted"] != true {
			t.Errorf("access log = %v, want aborted", access)
		}
	})
}

func TestAccessLogRecordsWhatTheClientGot(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantStatus int
		wantBody   string
	}{
		{
			name: "an error after the header was sent keeps the first status",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
				internalErrorHandler(slog.New(slog.DiscardHandler))(w, r, errors.New("write failed"))
			},
			wantStatus: http.StatusOK,
			wantBody:   "ok",
		},
		{
			name: "a write without WriteHeader is a 200",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("implicit"))
			},
			wantStatus: http.StatusOK,
			wantBody:   "implicit",
		},
		{
			name: "an informational status is not the final one",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusNotFound)
			},
			wantStatus: http.StatusNotFound,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, logs := newMiddlewareServer(t, test.handler)

			response, err := doRequest(t, http.MethodGet, server.URL+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer closeBody(t, response)

			body, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}

			if response.StatusCode != test.wantStatus || string(body) != test.wantBody {
				t.Errorf("response = %d %q, want %d %q", response.StatusCode, body, test.wantStatus, test.wantBody)
			}
			if access := logs.find(t, "request"); access == nil || access["status"] != float64(test.wantStatus) {
				t.Errorf("access log = %v, want status %d", access, test.wantStatus)
			} else if remote, _ := access["remote_addr"].(string); !strings.HasPrefix(remote, "127.0.0.1:") {
				t.Errorf("access log remote_addr = %q, want the client's address", remote)
			}
		})
	}
}

func TestRequestBodyLimit(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	readBody := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			badRequestHandler(logger)(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server, _ := newMiddlewareServer(t, readBody)

	response, err := doRequest(t, http.MethodPost, server.URL+"/", bytes.NewReader(make([]byte, maxRequestBodyBytes+1)))
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, response)

	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusRequestEntityTooLarge)
	}
	if contentType := response.Header.Get("Content-Type"); contentType != problemContentType {
		t.Errorf("Content-Type = %q, want %q", contentType, problemContentType)
	}
	if !response.Close {
		t.Error("the connection stays open, want Connection: close after an oversized body")
	}
}

func TestAccessLogNamesTheRoute(t *testing.T) {
	logs := &logBuffer{}
	server := newTestServerWithConfig(t, Config{
		Database: fakeDatabase{},
		Frontend: builtFrontend,
		Logger:   slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})

	want := map[string]string{"/api/health": "GET /api/health", "/settings/security": "GET /"}
	for path := range want {
		response, err := doRequest(t, http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		closeBody(t, response)
	}

	got := map[string]string{}
	for _, record := range logs.records(t) {
		if record["msg"] == "request" {
			got[fmt.Sprint(record["path"])] = fmt.Sprint(record["pattern"])
		}
	}
	for path, pattern := range want {
		if got[path] != pattern {
			t.Errorf("%s logged with pattern %q, want %q", path, got[path], pattern)
		}
	}
}

func TestAPIRequestsHaveADeadline(t *testing.T) {
	var deadline time.Time
	var ok bool
	handler := withDeadline(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		deadline, ok = r.Context().Deadline()
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/health", nil))

	if left := time.Until(deadline); !ok || left > requestTimeout || left < requestTimeout-time.Second {
		t.Errorf("deadline in %v (set %v), want %v", left, ok, requestTimeout)
	}
}

func TestIndexAnswersNotModified(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	first, err := doRequest(t, http.MethodGet, server.URL+"/reviews/42", nil)
	if err != nil {
		t.Fatal(err)
	}
	closeBody(t, first)
	etag := first.Header.Get("ETag")
	if etag == "" {
		t.Fatal("index.html has no ETag")
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("If-None-Match", etag)
	again, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, again)
	body, err := io.ReadAll(again.Body)
	if err != nil {
		t.Fatal(err)
	}
	if again.StatusCode != http.StatusNotModified || len(body) != 0 || again.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("with If-None-Match: %d, %d bytes, Cache-Control %q; want 304 without a body, no-cache", again.StatusCode, len(body), again.Header.Get("Cache-Control"))
	}
}

package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
)

type fakeDatabase struct {
	err error
}

func (f fakeDatabase) Ping(context.Context) error {
	return f.err
}

const builtIndex = "<!doctype html><title>app</title>"

var builtFrontend = fstest.MapFS{
	"index.html":           {Data: []byte(builtIndex)},
	"assets/app-1a2b3c.js": {Data: []byte("console.log('app')")},
	"favicon.svg":          {Data: []byte("<svg/>")},
	".gitkeep":             {Data: []byte("")},
}

func newTestServer(t *testing.T, db fakeDatabase, frontend fstest.MapFS) *httptest.Server {
	t.Helper()

	return newTestServerWithConfig(t, Config{Database: db, Frontend: frontend})
}

func newTestServerWithConfig(t *testing.T, config Config) *httptest.Server {
	t.Helper()

	if config.Logger == nil {
		config.Logger = slog.New(slog.DiscardHandler)
	}
	if config.AppURL == nil {
		config.AppURL = &url.URL{Scheme: "http", Host: "localhost:8080"}
	}
	handler, err := New(config)
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return server
}

type result struct {
	status int
	header http.Header
	body   string
}

func send(t *testing.T, method, url string) result {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}

	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}

	return result{status: response.StatusCode, header: response.Header, body: string(body)}
}

func TestHealth(t *testing.T) {
	tests := []struct {
		name         string
		databaseErr  error
		wantStatus   int
		wantHealth   string
		wantDatabase string
	}{
		{name: "database answers", wantStatus: http.StatusOK, wantHealth: "ok", wantDatabase: "ok"},
		{name: "database down", databaseErr: errors.New("connection refused"), wantStatus: http.StatusServiceUnavailable, wantHealth: "unavailable", wantDatabase: "unreachable"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer(t, fakeDatabase{err: test.databaseErr}, builtFrontend)

			got := send(t, http.MethodGet, server.URL+HealthPath)

			if got.status != test.wantStatus {
				t.Fatalf("status = %d, want %d", got.status, test.wantStatus)
			}

			var health struct {
				Status   string `json:"status"`
				Database string `json:"database"`
			}
			if err := json.Unmarshal([]byte(got.body), &health); err != nil {
				t.Fatalf("decode %q: %v", got.body, err)
			}

			if health.Status != test.wantHealth || health.Database != test.wantDatabase {
				t.Fatalf("health = %+v, want status %q and database %q", health, test.wantHealth, test.wantDatabase)
			}
		})
	}
}

func TestRouting(t *testing.T) {
	tests := []struct {
		name             string
		frontend         fstest.MapFS
		method           string
		path             string
		wantStatus       int
		wantCacheControl string
		wantContentType  string
		wantAllow        string
		wantBody         string
	}{
		{name: "root serves index", frontend: builtFrontend, method: http.MethodGet, path: "/", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "client route falls back to index", frontend: builtFrontend, method: http.MethodGet, path: "/reviews/42", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "hashed asset is cached for a year", frontend: builtFrontend, method: http.MethodGet, path: "/assets/app-1a2b3c.js", wantStatus: http.StatusOK, wantCacheControl: "public, max-age=31536000, immutable", wantBody: "console.log('app')"},
		{name: "other static file is served", frontend: builtFrontend, method: http.MethodGet, path: "/favicon.svg", wantStatus: http.StatusOK, wantBody: "<svg/>"},
		{name: "hidden file is not served", frontend: builtFrontend, method: http.MethodGet, path: "/.gitkeep", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "missing asset is not found", frontend: builtFrontend, method: http.MethodGet, path: "/assets/missing.js", wantStatus: http.StatusNotFound},
		{name: "unknown API path is not found", frontend: builtFrontend, method: http.MethodGet, path: "/api/unknown", wantStatus: http.StatusNotFound, wantCacheControl: "no-store", wantContentType: problemContentType},
		{name: "any method on an unknown API path is not found", frontend: builtFrontend, method: http.MethodPost, path: "/api/unknown", wantStatus: http.StatusNotFound, wantCacheControl: "no-store", wantContentType: problemContentType},
		{name: "HEAD on an API route", frontend: builtFrontend, method: http.MethodHead, path: HealthPath, wantStatus: http.StatusOK, wantCacheControl: "no-store"},
		{name: "wrong method on an API route", frontend: builtFrontend, method: http.MethodPost, path: HealthPath, wantStatus: http.StatusMethodNotAllowed, wantCacheControl: "no-store", wantContentType: problemContentType, wantAllow: "GET, HEAD"},
		{name: "wrong method on a page", frontend: builtFrontend, method: http.MethodPost, path: "/reviews/42", wantStatus: http.StatusMethodNotAllowed, wantContentType: "text/plain; charset=utf-8", wantAllow: "GET, HEAD"},
		{name: "unbuilt frontend says so", frontend: fstest.MapFS{}, method: http.MethodGet, path: "/", wantStatus: http.StatusServiceUnavailable},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer(t, fakeDatabase{}, test.frontend)

			got := send(t, test.method, server.URL+test.path)

			if got.status != test.wantStatus {
				t.Fatalf("status = %d, want %d", got.status, test.wantStatus)
			}

			if cacheControl := got.header.Get("Cache-Control"); cacheControl != test.wantCacheControl {
				t.Errorf("Cache-Control = %q, want %q", cacheControl, test.wantCacheControl)
			}

			if contentType := got.header.Get("Content-Type"); test.wantContentType != "" && contentType != test.wantContentType {
				t.Errorf("Content-Type = %q, want %q", contentType, test.wantContentType)
			}

			if allow := got.header.Get("Allow"); allow != test.wantAllow {
				t.Errorf("Allow = %q, want %q", allow, test.wantAllow)
			}

			if test.wantBody != "" && got.body != test.wantBody {
				t.Errorf("body = %q, want %q", got.body, test.wantBody)
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	wantHeaders := map[string]string{
		"Content-Security-Policy":    contentSecurityPolicy,
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "no-referrer",
		"Cross-Origin-Opener-Policy": "same-origin",
	}

	for _, path := range []string{"/", HealthPath, "/api/unknown"} {
		got := send(t, http.MethodGet, server.URL+path)

		for name, want := range wantHeaders {
			if value := got.header.Get(name); value != want {
				t.Errorf("%s: %s = %q, want %q", path, name, value, want)
			}
		}
	}
}

func TestAPIResponsesAreNotCached(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	tests := []struct {
		method           string
		path             string
		wantCacheControl string
	}{
		{method: http.MethodGet, path: HealthPath, wantCacheControl: "no-store"},
		{method: http.MethodGet, path: "/api/unknown", wantCacheControl: "no-store"},
		{method: http.MethodPost, path: HealthPath, wantCacheControl: "no-store"},
		{method: http.MethodGet, path: "/", wantCacheControl: "no-cache"},
		{method: http.MethodGet, path: "/assets/app-1a2b3c.js", wantCacheControl: "public, max-age=31536000, immutable"},
	}

	for _, test := range tests {
		got := send(t, test.method, server.URL+test.path)
		if cacheControl := got.header.Get("Cache-Control"); cacheControl != test.wantCacheControl {
			t.Errorf("%s %s: Cache-Control = %q, want %q", test.method, test.path, cacheControl, test.wantCacheControl)
		}
	}
}

func TestProblemResponses(t *testing.T) {
	discard := slog.New(slog.DiscardHandler)
	secret := "password authentication failed for user app"

	tests := []struct {
		name       string
		handle     func(w http.ResponseWriter, r *http.Request)
		wantStatus int
		wantTitle  string
		wantDetail string
	}{
		{
			name: "request body too large",
			handle: func(w http.ResponseWriter, r *http.Request) {
				badRequestHandler(discard)(w, r, fmt.Errorf("can't decode JSON body: %w", &http.MaxBytesError{Limit: maxRequestBodyBytes}))
			},
			wantStatus: http.StatusRequestEntityTooLarge,
			wantTitle:  "Request Entity Too Large",
			wantDetail: "The request body must not exceed 1048576 bytes.",
		},
		{
			name: "invalid request, whose cause stays in the log",
			handle: func(w http.ResponseWriter, r *http.Request) {
				badRequestHandler(discard)(w, r, errors.New("invalid format for parameter id"))
			},
			wantStatus: http.StatusBadRequest,
			wantTitle:  "Bad Request",
			wantDetail: "The request is not valid.",
		},
		{
			name: "internal error hides its cause",
			handle: func(w http.ResponseWriter, r *http.Request) {
				internalErrorHandler(discard)(w, r, errors.New(secret))
			},
			wantStatus: http.StatusInternalServerError,
			wantTitle:  "Internal Server Error",
			wantDetail: internalErrorDetail,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/unknown", nil)

			test.handle(recorder, request)

			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, test.wantStatus)
			}

			if contentType := recorder.Header().Get("Content-Type"); contentType != problemContentType {
				t.Errorf("Content-Type = %q, want %q", contentType, problemContentType)
			}

			body := recorder.Body.String()
			if strings.Contains(body, secret) {
				t.Fatalf("body = %q, leaks the internal error", body)
			}

			var problem struct {
				Type   string `json:"type"`
				Title  string `json:"title"`
				Status int    `json:"status"`
				Detail string `json:"detail"`
			}
			if err := json.Unmarshal([]byte(body), &problem); err != nil {
				t.Fatalf("decode %q: %v", body, err)
			}

			if problem.Type != blankProblemType || problem.Title != test.wantTitle || problem.Status != test.wantStatus || problem.Detail != test.wantDetail {
				t.Errorf("problem = %+v, want type %q, title %q, status %d, detail %q", problem, blankProblemType, test.wantTitle, test.wantStatus, test.wantDetail)
			}
		})
	}
}

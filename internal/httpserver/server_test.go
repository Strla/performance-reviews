package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

	server := httptest.NewServer(New(db, frontend, slog.New(slog.DiscardHandler)))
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
		wantBody         string
	}{
		{name: "root serves index", frontend: builtFrontend, method: http.MethodGet, path: "/", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "client route falls back to index", frontend: builtFrontend, method: http.MethodGet, path: "/reviews/42", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "hashed asset is cached for a year", frontend: builtFrontend, method: http.MethodGet, path: "/assets/app-1a2b3c.js", wantStatus: http.StatusOK, wantCacheControl: "public, max-age=31536000, immutable", wantBody: "console.log('app')"},
		{name: "other static file is served", frontend: builtFrontend, method: http.MethodGet, path: "/favicon.svg", wantStatus: http.StatusOK, wantBody: "<svg/>"},
		{name: "hidden file is not served", frontend: builtFrontend, method: http.MethodGet, path: "/.gitkeep", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: builtIndex},
		{name: "missing asset is not found", frontend: builtFrontend, method: http.MethodGet, path: "/assets/missing.js", wantStatus: http.StatusNotFound},
		{name: "unknown API path is not found", frontend: builtFrontend, method: http.MethodGet, path: "/api/unknown", wantStatus: http.StatusNotFound, wantBody: `{"message":"No API route matches this path."}` + "\n"},
		{name: "wrong method on an API route", frontend: builtFrontend, method: http.MethodPost, path: HealthPath, wantStatus: http.StatusMethodNotAllowed},
		{name: "wrong method on a page", frontend: builtFrontend, method: http.MethodPost, path: "/reviews/42", wantStatus: http.StatusMethodNotAllowed},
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

func TestInternalErrorHidesDetails(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, HealthPath, nil)
	secret := "password authentication failed for user app"

	internalErrorHandler(slog.New(slog.DiscardHandler))(recorder, request, errors.New(secret))

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusInternalServerError)
	}

	if body := recorder.Body.String(); strings.Contains(body, secret) || !strings.Contains(body, internalErrorMessage) {
		t.Fatalf("body = %q, want the generic message without the error details", body)
	}
}

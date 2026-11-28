package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

type fakeDatabase struct {
	err error
}

func (f fakeDatabase) Ping(context.Context) error {
	return f.err
}

var builtFrontend = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html><title>app</title>")},
	"assets/app-1a2b3c.js": {Data: []byte("console.log('app')")},
	"favicon.svg":          {Data: []byte("<svg/>")},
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

func get(t *testing.T, url string) result {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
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

			got := get(t, server.URL+"/api/health")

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
		path             string
		wantStatus       int
		wantCacheControl string
		wantBody         string
	}{
		{name: "root serves index", frontend: builtFrontend, path: "/", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: "<!doctype html><title>app</title>"},
		{name: "client route falls back to index", frontend: builtFrontend, path: "/reviews/42", wantStatus: http.StatusOK, wantCacheControl: "no-cache", wantBody: "<!doctype html><title>app</title>"},
		{name: "hashed asset is cached for a year", frontend: builtFrontend, path: "/assets/app-1a2b3c.js", wantStatus: http.StatusOK, wantCacheControl: "public, max-age=31536000, immutable", wantBody: "console.log('app')"},
		{name: "other static file is served", frontend: builtFrontend, path: "/favicon.svg", wantStatus: http.StatusOK, wantBody: "<svg/>"},
		{name: "missing asset is not found", frontend: builtFrontend, path: "/assets/missing.js", wantStatus: http.StatusNotFound},
		{name: "unknown API path is not found", frontend: builtFrontend, path: "/api/unknown", wantStatus: http.StatusNotFound},
		{name: "unbuilt frontend says so", frontend: fstest.MapFS{}, path: "/", wantStatus: http.StatusServiceUnavailable},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer(t, fakeDatabase{}, test.frontend)

			got := get(t, server.URL+test.path)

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

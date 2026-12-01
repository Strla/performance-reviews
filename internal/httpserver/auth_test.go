package httpserver

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

// browser sends requests the way the app's pages do, keeping cookies between them.
type browser struct {
	t      *testing.T
	base   string
	client *http.Client
}

func newBrowser(t *testing.T, base string) *browser {
	t.Helper()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}

	return &browser{t: t, base: base, client: &http.Client{Jar: jar}}
}

// do sends a request as the app's own page would; extra headers override those.
func (b *browser) do(method, path string, body any, extra map[string]string) result {
	b.t.Helper()

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			b.t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
	}

	request, err := http.NewRequestWithContext(b.t.Context(), method, b.base+path, reader)
	if err != nil {
		b.t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	for name, value := range extra {
		request.Header.Set(name, value)
	}

	response, err := b.client.Do(request)
	if err != nil {
		b.t.Fatal(err)
	}
	defer closeBody(b.t, response)

	data, err := io.ReadAll(response.Body)
	if err != nil {
		b.t.Fatal(err)
	}

	return result{status: response.StatusCode, header: response.Header, body: string(data)}
}

func (b *browser) sessionCookie() string {
	b.t.Helper()

	return b.cookie("session")
}

// cookie returns the value of the browser's cookie called name, or "" when it has none.
func (b *browser) cookie(name string) string {
	b.t.Helper()

	base, err := url.Parse(b.base)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, cookie := range b.client.Jar.Cookies(base) {
		if cookie.Name == name {
			return cookie.Value
		}
	}

	return ""
}

// withCookie returns the header that sends an old session cookie, as a browser that kept it would.
func withCookie(token string) map[string]string {
	return map[string]string{"Cookie": "session=" + token}
}

func wantStatus(t *testing.T, step string, got result, status int) {
	t.Helper()

	if got.status != status {
		t.Fatalf("%s: status = %d (%s), want %d", step, got.status, got.body, status)
	}
}

func wantProblem(t *testing.T, step string, got result, status int, detail string) {
	t.Helper()

	wantStatus(t, step, got, status)
	if challenge := got.header.Get("WWW-Authenticate"); (status == http.StatusUnauthorized) != (challenge != "") {
		t.Errorf("%s: WWW-Authenticate = %q; a 401 must carry one, other statuses not", step, challenge)
	}
	if contentType := got.header.Get("Content-Type"); contentType != problemContentType {
		t.Errorf("%s: Content-Type = %q, want %q", step, contentType, problemContentType)
	}

	var problem api.Problem
	if err := json.Unmarshal([]byte(got.body), &problem); err != nil {
		t.Fatalf("%s: decode %q: %v", step, got.body, err)
	}
	if problem.Status != status || problem.Detail == nil || !strings.Contains(*problem.Detail, detail) {
		t.Errorf("%s: problem = %s, want status %d and a detail with %q", step, got.body, status, detail)
	}
}

func TestSignInAndOut(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	store := database.NewStore(postgres.API)

	appURL, err := url.Parse("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    store,
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
	})

	ana := newBrowser(t, server.URL)

	setupToken, setupHash := auth.NewToken()
	err = store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		_, err := q.CreateSetupLink(ctx, setupHash)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	setup := api.Setup{Token: setupToken, OrganizationName: " Example ", Name: " Ana ", Email: " ana@example.com "}

	wantProblem(t, "me before signing in", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusUnauthorized, api.NotSignedIn)

	badEmail := setup
	badEmail.Email = "Ana <ana@example.com>"
	wantProblem(t, "setup with a bad email", ana.do(http.MethodPost, "/api/auth/setup", badEmail, nil), http.StatusBadRequest, "email address")

	nul := setup
	nul.OrganizationName = "Ex\x00ample"
	wantProblem(t, "setup with a NUL in the name", ana.do(http.MethodPost, "/api/auth/setup", nul, nil), http.StatusBadRequest, "cannot be used")

	wrongToken := setup
	wrongToken.Token = "wrong"
	wantProblem(t, "setup with a wrong token", ana.do(http.MethodPost, "/api/auth/setup", wrongToken, nil), http.StatusForbidden, "setup link")

	wantProblem(t, "setup from another site", ana.do(http.MethodPost, "/api/auth/setup", setup, map[string]string{"Sec-Fetch-Site": "cross-site"}),
		http.StatusForbidden, "app's own pages")

	got := ana.do(http.MethodPost, "/api/auth/setup", setup, nil)
	wantStatus(t, "setup", got, http.StatusNoContent)
	cookie := got.header.Get("Set-Cookie")
	for _, part := range []string{"session=", "Path=/", "Max-Age=2592000", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(cookie, part) {
			t.Errorf("Set-Cookie = %q, want it to contain %q", cookie, part)
		}
	}
	setupSession := ana.sessionCookie()

	got = ana.do(http.MethodGet, "/api/me", nil, nil)
	wantStatus(t, "me after setup", got, http.StatusOK)
	var me api.Me
	if err := json.Unmarshal([]byte(got.body), &me); err != nil {
		t.Fatal(err)
	}
	if me.Name != "Ana" || me.Email != "ana@example.com" || me.Role != api.MeRoleAdmin || me.OrganizationName != "Example" {
		t.Errorf("me = %+v, want Ana, the admin of Example, with trimmed values", me)
	}

	wantProblem(t, "setup again", ana.do(http.MethodPost, "/api/auth/setup", setup, nil), http.StatusForbidden, "setup link")

	wantProblem(t, "sign-out from another site", ana.do(http.MethodPost, "/api/auth/sign-out", nil, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}),
		http.StatusForbidden, "app's own pages")
	wantStatus(t, "me after the cross-site sign-out", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)

	// A sign-in link, as `admin login-link` makes it, signs Ana in and ends her setup session.
	linkToken, linkHash := auth.NewToken()
	if _, err := db.New(postgres.Owner).CreateLoginLink(ctx, db.CreateLoginLinkParams{LinkHash: linkHash, Email: "ANA@example.com"}); err != nil {
		t.Fatal(err)
	}
	wantProblem(t, "link without a token", ana.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{}, nil), http.StatusBadRequest, "token")
	wantStatus(t, "sign in with the link", ana.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{Token: linkToken}, nil), http.StatusNoContent)
	if ana.sessionCookie() == setupSession {
		t.Fatal("signing in kept the old session token")
	}
	wantStatus(t, "me with the new session", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)
	wantProblem(t, "the link again", ana.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{Token: linkToken}, nil), http.StatusForbidden, "sign-in link")

	stale := newBrowser(t, server.URL)
	got = stale.do(http.MethodGet, "/api/me", nil, withCookie(setupSession))
	wantProblem(t, "me with the ended setup session", got, http.StatusUnauthorized, api.SessionEnded)
	if removal := got.header.Get("Set-Cookie"); !strings.Contains(removal, "session=;") || !strings.Contains(removal, "Max-Age=0") {
		t.Errorf("Set-Cookie = %q, want the cookie removed", removal)
	}
	wantStatus(t, "health with the ended session", stale.do(http.MethodGet, HealthPath, nil, withCookie(setupSession)), http.StatusOK)

	got = ana.do(http.MethodPost, "/api/auth/sign-out", nil, nil)
	wantStatus(t, "sign out", got, http.StatusNoContent)
	if ana.sessionCookie() != "" {
		t.Errorf("the cookie is still there after signing out; Set-Cookie = %q", got.header.Get("Set-Cookie"))
	}
	wantProblem(t, "me after signing out", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusUnauthorized, api.NotSignedIn)
	wantStatus(t, "sign out again", ana.do(http.MethodPost, "/api/auth/sign-out", nil, nil), http.StatusNoContent)

	// Signing in as someone else on a shared computer ends the session the browser had.
	var organizationID uuid.UUID
	if err := postgres.Owner.QueryRow(ctx, "SELECT id FROM organizations").Scan(&organizationID); err != nil {
		t.Fatal(err)
	}
	owner := db.New(postgres.Owner)
	if _, err := owner.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: "bo@example.com", Name: "Bo", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	signInWithNewLink := func(b *browser, email string) {
		t.Helper()

		token, hash := auth.NewToken()
		if _, err := owner.CreateLoginLink(ctx, db.CreateLoginLinkParams{LinkHash: hash, Email: email}); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "sign in as "+email, b.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{Token: token}, nil), http.StatusNoContent)
	}

	shared := newBrowser(t, server.URL)
	signInWithNewLink(shared, "bo@example.com")
	boSession := shared.sessionCookie()
	signInWithNewLink(shared, "ana@example.com")

	wantProblem(t, "me with Bo's earlier session", stale.do(http.MethodGet, "/api/me", nil, withCookie(boSession)), http.StatusUnauthorized, api.SessionEnded)
}

func TestCrossOriginRequests(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	tests := []struct {
		name       string
		method     string
		path       string
		headers    map[string]string
		wantStatus int
	}{
		{name: "same origin", method: http.MethodPost, path: "/api/auth/sign-out", headers: map[string]string{"Sec-Fetch-Site": "same-origin"}, wantStatus: http.StatusNoContent},
		{name: "not from a browser", method: http.MethodPost, path: "/api/auth/sign-out", wantStatus: http.StatusNoContent},
		{name: "another site", method: http.MethodPost, path: "/api/auth/sign-out", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}, wantStatus: http.StatusForbidden},
		{name: "another origin of the same site", method: http.MethodPost, path: "/api/auth/sign-out", headers: map[string]string{"Sec-Fetch-Site": "same-site"}, wantStatus: http.StatusForbidden},
		{name: "an older browser on another origin", method: http.MethodPost, path: "/api/auth/sign-out", headers: map[string]string{"Origin": "https://evil.example"}, wantStatus: http.StatusForbidden},
		{name: "a read from another site", method: http.MethodGet, path: HealthPath, headers: map[string]string{"Sec-Fetch-Site": "cross-site"}, wantStatus: http.StatusOK},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequestWithContext(t.Context(), test.method, server.URL+test.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			for name, value := range test.headers {
				request.Header.Set(name, value)
			}

			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			closeBody(t, response)

			if response.StatusCode != test.wantStatus {
				t.Errorf("status = %d, want %d", response.StatusCode, test.wantStatus)
			}
			if test.wantStatus == http.StatusForbidden && response.Header.Get("Content-Type") != problemContentType {
				t.Errorf("Content-Type = %q, want %q", response.Header.Get("Content-Type"), problemContentType)
			}
		})
	}
}

func TestSignedInOperationsNeedACookie(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	got := send(t, http.MethodGet, server.URL+"/api/me")
	if got.status != http.StatusUnauthorized || got.header.Get("Content-Type") != problemContentType || got.header.Get("Cache-Control") != "no-store" {
		t.Errorf("GET /api/me = %d, %q, %q; want a 401 problem that is not stored", got.status, got.header.Get("Content-Type"), got.header.Get("Cache-Control"))
	}
}

func TestHSTSOnlyOverHTTPS(t *testing.T) {
	for _, test := range []struct {
		appURL string
		want   string
	}{
		{appURL: "https://reviews.example.com", want: "max-age=31536000"},
		{appURL: "http://localhost:8080", want: ""},
	} {
		t.Run(test.appURL, func(t *testing.T) {
			appURL, err := url.Parse(test.appURL)
			if err != nil {
				t.Fatal(err)
			}
			server := newTestServerWithConfig(t, Config{AppURL: appURL, Database: fakeDatabase{}, Frontend: builtFrontend})

			for _, path := range []string{"/", HealthPath} {
				if got := send(t, http.MethodGet, server.URL+path).header.Get("Strict-Transport-Security"); got != test.want {
					t.Errorf("%s: Strict-Transport-Security = %q, want %q", path, got, test.want)
				}
			}
		})
	}
}

// An older browser sends Origin but no Sec-Fetch-Site; behind a proxy that rewrites Host, the Origin no longer
// matches it, so only APP_URL's trusted origin lets the request through.
func TestCrossOriginTrustsAppURL(t *testing.T) {
	appURL, err := url.Parse("https://reviews.example.com")
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		appURL *url.URL
		origin string
		want   int
	}{
		{name: "the app's origin", appURL: appURL, origin: "https://reviews.example.com", want: http.StatusNoContent},
		{name: "another origin", appURL: appURL, origin: "https://evil.example", want: http.StatusForbidden},
		{name: "another app's origin", appURL: &url.URL{Scheme: "https", Host: "people.example.com"}, origin: "https://reviews.example.com", want: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServerWithConfig(t, Config{AppURL: test.appURL, Database: fakeDatabase{}, Frontend: builtFrontend})

			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/auth/sign-out", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Origin", test.origin)

			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			closeBody(t, response)

			if response.StatusCode != test.want {
				t.Errorf("status = %d, want %d", response.StatusCode, test.want)
			}
		})
	}
}

func TestNewNeedsTheAppURL(t *testing.T) {
	if _, err := New(Config{Database: fakeDatabase{}, Frontend: builtFrontend}); err == nil {
		t.Fatal("New without an AppURL succeeded; passkeys, HSTS and the trusted origin would be off")
	}
}

// What the client is told about a request the API cannot read: enough to correct it, without the decoder's
// Go names.
func TestBadRequestDetails(t *testing.T) {
	server := newTestServer(t, fakeDatabase{}, builtFrontend)

	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
		want   string
	}{
		{name: "a field of the wrong type", method: http.MethodPost, path: "/api/auth/link", body: `{"token":5}`, want: `The field "token" has the wrong type.`},
		{name: "no body", method: http.MethodPost, path: "/api/auth/link", body: ``, want: "The request body must be a JSON object, as the API describes."},
		{name: "not JSON", method: http.MethodPost, path: "/api/auth/link", body: `{"token":`, want: "The request body must be a JSON object, as the API describes."},
		{name: "an id that is not a UUID", method: http.MethodPatch, path: "/api/me/passkeys/not-a-uuid", body: `{"name":"x"}`, want: "The passkeyId in the address is not valid."},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequestWithContext(t.Context(), test.method, server.URL+test.path, strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")

			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer closeBody(t, response)

			var problem api.Problem
			if err := json.NewDecoder(response.Body).Decode(&problem); err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusBadRequest || problem.Detail == nil || *problem.Detail != test.want {
				t.Errorf("%d %+v, want 400 with %q", response.StatusCode, problem.Detail, test.want)
			}
		})
	}
}

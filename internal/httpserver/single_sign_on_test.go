package httpserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/oidc"
	"github.com/strla/performance-reviews/internal/oidc/fakeprovider"
)

// arrive opens the address the identity provider sends the browser back to, and returns where the app sends it
// next, without following.
func (b *browser) arrive(back url.Values) (location string, response result) {
	b.t.Helper()

	client := *b.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request, err := http.NewRequestWithContext(b.t.Context(), http.MethodGet, b.base+oidc.CallbackPath+"?"+back.Encode(), nil)
	if err != nil {
		b.t.Fatal(err)
	}
	// The provider's page sent the browser here: a navigation from another site.
	request.Header.Set("Sec-Fetch-Site", "cross-site")

	got, err := client.Do(request)
	if err != nil {
		b.t.Fatal(err)
	}
	defer closeBody(b.t, got)
	body, err := io.ReadAll(got.Body)
	if err != nil {
		b.t.Fatal(err)
	}

	return got.Header.Get("Location"), result{status: got.StatusCode, header: got.Header, body: string(body)}
}

// startSingleSignOn starts a sign-in in b and returns the provider's address.
func (b *browser) startSingleSignOn(redirect string) string {
	b.t.Helper()

	got := b.do(http.MethodPost, "/api/auth/oidc/start", api.SingleSignOnStart{Redirect: &redirect}, nil)
	wantStatus(b.t, "start a single sign-on", got, http.StatusOK)
	var started api.SingleSignOnRedirect
	if err := json.Unmarshal([]byte(got.body), &started); err != nil {
		b.t.Fatal(err)
	}

	return started.Url
}

func TestSingleSignOn(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	store := database.NewStore(postgres.API)
	owner := db.New(postgres.Owner)

	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	fake := fakeprovider.New(t)
	provider := oidc.New(config.OIDC{
		Issuer: fake.URL, ClientID: fakeprovider.ClientID, ClientSecret: fakeprovider.ClientSecret, Name: "Acme SSO", Kind: config.OIDCGeneric,
	}, appURL, nil)
	logs := &logBuffer{}
	server := newTestServerWithConfig(t, Config{
		AppURL:       appURL,
		Database:     postgres.API,
		Store:        store,
		Auth:         db.New(postgres.Auth),
		Cookies:      auth.NewCookies(appURL),
		SingleSignOn: provider,
		Frontend:     builtFrontend,
		Logger:       slog.New(slog.NewJSONHandler(logs, nil)),
	})

	// Ana sets the organization up in another browser, so her own starts signed out.
	setupToken, setupHash := auth.NewToken()
	err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		_, err := q.CreateSetupLink(ctx, setupHash)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "setup", newBrowser(t, server.URL).do(http.MethodPost, "/api/auth/setup",
		api.Setup{Token: setupToken, OrganizationName: "Example", Name: "Ana", Email: "ana@example.com"}, nil), http.StatusNoContent)
	var organizationID uuid.UUID
	if err := postgres.Owner.QueryRow(ctx, "SELECT id FROM organizations").Scan(&organizationID); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"bo@example.com", "cy@example.com"} {
		if _, err := owner.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: email, Name: email, Role: "member"}); err != nil {
			t.Fatal(err)
		}
	}
	me := func(b *browser) string {
		t.Helper()
		got := b.do(http.MethodGet, "/api/me", nil, nil)
		if got.status != http.StatusOK {
			return ""
		}
		var person api.Me
		if err := json.Unmarshal([]byte(got.body), &person); err != nil {
			t.Fatal(err)
		}
		return person.Email
	}

	got := newBrowser(t, server.URL).do(http.MethodGet, "/api/auth/methods", nil, nil)
	if got.status != http.StatusOK || !strings.Contains(got.body, `"singleSignOn":{"name":"Acme SSO"}`) {
		t.Errorf("methods: %d %s, want single sign-on named Acme SSO", got.status, got.body)
	}

	// Ana signs in, and goes where she was going.
	ana := newBrowser(t, server.URL)
	got = ana.do(http.MethodPost, "/api/auth/oidc/start", api.SingleSignOnStart{Redirect: new("/settings/security?tab=1")}, nil)
	wantStatus(t, "start", got, http.StatusOK)
	cookie := got.header.Get("Set-Cookie")
	for _, part := range []string{"sso=", "Path=/", "Max-Age=600", "HttpOnly", "SameSite=Lax"} {
		if !strings.Contains(cookie, part) {
			t.Errorf("Set-Cookie = %q, want it to contain %q", cookie, part)
		}
	}
	var started api.SingleSignOnRedirect
	if err := json.Unmarshal([]byte(got.body), &started); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(started.Url, fake.URL+"/auth?") {
		t.Errorf("the browser goes to %q, want the provider's authorization endpoint", started.Url)
	}

	back := fake.Authorize(t, started.Url)
	location, got := ana.arrive(back)
	if got.status != http.StatusSeeOther || location != "/settings/security?tab=1" {
		t.Fatalf("callback: %d to %q, want 303 to /settings/security?tab=1", got.status, location)
	}
	if session := got.header.Get("Set-Cookie"); !strings.Contains(session, "session=") || !strings.Contains(session, "SameSite=Strict") {
		t.Errorf("callback Set-Cookie = %q, want the Strict session cookie", session)
	}
	if email := me(ana); email != "ana@example.com" {
		t.Errorf("signed in as %q, want ana@example.com", email)
	}

	// Used up, the sign-in no longer says where the browser was going.
	location, _ = ana.arrive(back)
	if location != "/sign-in?sso=expired" {
		t.Errorf("the same answer again goes to %q, want the sign-in page with sso=expired", location)
	}

	// Two tabs of one browser sign in at once; the browser keeps one token for both.
	tabs := newBrowser(t, server.URL)
	first := tabs.startSingleSignOn("/first")
	token := tabs.cookie("sso")
	second := tabs.startSingleSignOn("/second")
	if tabs.cookie("sso") != token {
		t.Error("the second sign-in replaced the browser's single sign-on token")
	}
	firstBack, secondBack := fake.Authorize(t, first), fake.Authorize(t, second)
	if location, _ := tabs.arrive(firstBack); location != "/first" {
		t.Errorf("first tab goes to %q, want /first", location)
	}
	if location, _ := tabs.arrive(secondBack); location != "/second" {
		t.Errorf("second tab goes to %q, want /second", location)
	}

	// The answer only works in the browser that started the sign-in.
	stranger := newBrowser(t, server.URL)
	back = fake.Authorize(t, ana.startSingleSignOn("/"))
	if location, _ := stranger.arrive(back); location != "/sign-in?sso=expired" {
		t.Errorf("another browser goes to %q, want the sign-in page with sso=expired", location)
	}
	stranger.do(http.MethodPost, "/api/auth/oidc/start", nil, nil)
	if location, _ := stranger.arrive(back); location != "/sign-in?sso=expired" {
		t.Errorf("another browser with a token of its own goes to %q, want sso=expired", location)
	}

	wantProblem(t, "start from another site", stranger.do(http.MethodPost, "/api/auth/oidc/start", nil, map[string]string{"Sec-Fetch-Site": "cross-site"}),
		http.StatusForbidden, "app's own pages")

	// A sign-in never sends the browser to another site.
	for _, redirect := range []string{"//elsewhere.example/x", `/\elsewhere.example`, "https://elsewhere.example", "settings"} {
		b := newBrowser(t, server.URL)
		if location, _ := b.arrive(fake.Authorize(t, b.startSingleSignOn(redirect))); location != "/" {
			t.Errorf("redirect %q goes to %q, want /", redirect, location)
		}
	}

	// Signing in replaces the session the browser had.
	bo := newBrowser(t, server.URL)
	signInAs(t, bo, owner, "bo@example.com")
	boSession := bo.sessionCookie()
	fake.SignInAs(fakeprovider.Account{Subject: "bo", Email: "bo@example.com", EmailVerified: true})
	bo.arrive(fake.Authorize(t, bo.startSingleSignOn("/")))
	if me(bo) != "bo@example.com" || bo.sessionCookie() == boSession {
		t.Error("the single sign-on kept the earlier session token")
	}
	wantProblem(t, "Bo's earlier session", stranger.do(http.MethodGet, "/api/me", nil, withCookie(boSession)), http.StatusUnauthorized, api.SessionEnded)

	// Why a sign-in did not sign anyone in, for the sign-in page.
	tests := []struct {
		name    string
		setup   func()
		account fakeprovider.Account
		want    string
	}{
		{
			name:    "an address the provider does not vouch for",
			account: fakeprovider.Account{Subject: "cy", Email: "cy@example.com"},
			want:    "/sign-in?redirect=%2Fgoals&sso=unverified",
		},
		{
			name:    "an address nobody here has",
			account: fakeprovider.Account{Subject: "dan", Email: "dan@example.com", EmailVerified: true},
			want:    "/sign-in?redirect=%2Fgoals&sso=no-account",
		},
		{
			name:    "a second account with a linked person's address",
			account: fakeprovider.Account{Subject: "ana-2", Email: "ana@example.com", EmailVerified: true},
			want:    "/sign-in?redirect=%2Fgoals&sso=no-account",
		},
		{
			name:    "a token for another app",
			account: fakeprovider.Account{Subject: "ana", Claims: map[string]any{"aud": "another-app"}},
			want:    "/sign-in?redirect=%2Fgoals&sso=failed",
		},
		{
			name:    "the person cancelled at the provider",
			setup:   func() { fake.Deny("access_denied") },
			account: fakeprovider.Account{Subject: "ana"},
			want:    "/sign-in?redirect=%2Fgoals&sso=cancelled",
		},
		{
			name:    "another error from the provider",
			setup:   func() { fake.Deny("server_error") },
			account: fakeprovider.Account{Subject: "ana"},
			want:    "/sign-in?redirect=%2Fgoals&sso=failed",
		},
		{
			name:    "an answer that names another issuer",
			setup:   func() { fake.SetIssParameter("https://elsewhere.example") },
			account: fakeprovider.Account{Subject: "ana"},
			want:    "/sign-in?redirect=%2Fgoals&sso=failed",
		},
		{
			name:    "the provider's token endpoint fails",
			setup:   func() { fake.SetTokenStatus(http.StatusBadGateway) },
			account: fakeprovider.Account{Subject: "ana"},
			want:    "/sign-in?redirect=%2Fgoals&sso=unavailable",
		},
	}
	for _, test := range tests {
		fake.Deny("")
		fake.SetIssParameter("")
		fake.SetTokenStatus(0)
		if test.setup != nil {
			test.setup()
		}
		fake.SignInAs(test.account)

		b := newBrowser(t, server.URL)
		location, got := b.arrive(fake.Authorize(t, b.startSingleSignOn("/goals")))
		if got.status != http.StatusSeeOther || location != test.want {
			t.Errorf("%s: %d to %q, want 303 to %q", test.name, got.status, location, test.want)
		}
		if me(b) != "" {
			t.Errorf("%s: signed in", test.name)
		}
	}
	fake.Deny("")
	fake.SetIssParameter("")
	fake.SetTokenStatus(0)

	// A deactivated person's linked account signs no one in.
	if _, err := postgres.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE email = 'bo@example.com'"); err != nil {
		t.Fatal(err)
	}
	fake.SignInAs(fakeprovider.Account{Subject: "bo", Email: "bo@example.com", EmailVerified: true})
	b := newBrowser(t, server.URL)
	if location, _ := b.arrive(fake.Authorize(t, b.startSingleSignOn("/"))); location != "/sign-in?sso=deactivated" {
		t.Errorf("a deactivated person goes to %q, want sso=deactivated", location)
	}

	// Nothing secret reaches the log.
	for _, record := range logs.records(t) {
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{back.Get("code"), back.Get("state"), fakeprovider.ClientSecret, token} {
			if secret != "" && strings.Contains(string(line), secret) {
				t.Errorf("the log has a secret: %s", line)
			}
		}
	}
}

func TestSingleSignOnLimits(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	fake := fakeprovider.New(t)
	fake.SetDown(true)
	settings := config.OIDC{Issuer: fake.URL, ClientID: fakeprovider.ClientID, ClientSecret: fakeprovider.ClientSecret, Name: "Acme SSO", Kind: config.OIDCGeneric}
	server := newTestServerWithConfig(t, Config{
		AppURL:       appURL,
		Database:     postgres.API,
		Store:        database.NewStore(postgres.API),
		Auth:         db.New(postgres.Auth),
		Cookies:      auth.NewCookies(appURL),
		SingleSignOn: oidc.New(settings, appURL, nil),
		Frontend:     builtFrontend,
	})
	b := newBrowser(t, server.URL)

	got := b.do(http.MethodPost, "/api/auth/oidc/start", nil, nil)
	wantProblem(t, "start while the provider is down", got, http.StatusServiceUnavailable, "cannot be reached")
	if got.header.Get("Retry-After") != "10" {
		t.Errorf("Retry-After = %q, want 10", got.header.Get("Retry-After"))
	}

	// One client may start 30 sign-ins in 15 minutes; the failed start above was one.
	off := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    database.NewStore(postgres.API),
		Auth:     db.New(postgres.Auth),
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
	})
	for range 29 {
		b.do(http.MethodPost, "/api/auth/oidc/start", nil, nil)
	}
	wantProblem(t, "the 31st start", b.do(http.MethodPost, "/api/auth/oidc/start", nil, nil), http.StatusTooManyRequests, "Too many sign-ins")

	// Without a provider, the server offers no single sign-on.
	other := newBrowser(t, off.URL)
	if got := other.do(http.MethodGet, "/api/auth/methods", nil, nil); strings.Contains(got.body, "singleSignOn") {
		t.Errorf("methods without a provider: %s", got.body)
	}
	wantProblem(t, "start without a provider", other.do(http.MethodPost, "/api/auth/oidc/start", nil, nil), http.StatusServiceUnavailable, "not set up for single sign-on")
	if location, _ := other.arrive(url.Values{"state": {"x"}, "code": {"y"}}); location != "/sign-in?sso=unavailable" {
		t.Errorf("callback without a provider goes to %q, want sso=unavailable", location)
	}
}

// signInAs signs b in with a sign-in link for email.
func signInAs(t *testing.T, b *browser, owner *db.Queries, email string) {
	t.Helper()

	token, hash := auth.NewToken()
	if _, err := owner.CreateLoginLink(t.Context(), db.CreateLoginLinkParams{LinkHash: hash, Email: email}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "sign in as "+email, b.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{Token: token}, nil), http.StatusNoContent)
}

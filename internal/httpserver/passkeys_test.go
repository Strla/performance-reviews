package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/descope/virtualwebauthn"
	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/mail"
)

// authenticator is a software authenticator holding one passkey, as a browser on localhost:8080 uses it.
type authenticator struct {
	site       virtualwebauthn.RelyingParty
	device     virtualwebauthn.Authenticator
	credential virtualwebauthn.Credential
}

func newAuthenticator() *authenticator {
	return &authenticator{
		site: virtualwebauthn.RelyingParty{ID: "localhost", Name: "Performance Reviews", Origin: "http://localhost:8080"},
		device: virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{
			BackupEligible: true,
			BackupState:    true,
		}),
		credential: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
	}
}

// create answers the options of startPasskeyRegistration, keeping the user handle they name.
func (a *authenticator) create(t *testing.T, options string) json.RawMessage {
	t.Helper()

	parsed, err := virtualwebauthn.ParseAttestationOptions(options)
	if err != nil {
		t.Fatal(err)
	}
	a.device.Options.UserHandle = []byte(parsed.UserID)

	device := a.device
	device.Options.ClientExtensionResults = map[string]any{"credProps": map[string]any{"rk": true}}

	return json.RawMessage(virtualwebauthn.CreateAttestationResponse(a.site, device, a.credential, *parsed))
}

// get answers the options of startPasskeySignIn.
func (a *authenticator) get(t *testing.T, options string) json.RawMessage {
	t.Helper()

	parsed, err := virtualwebauthn.ParseAssertionOptions(options)
	if err != nil {
		t.Fatal(err)
	}

	return json.RawMessage(virtualwebauthn.CreateAssertionResponse(a.site, a.device, a.credential, *parsed))
}

func TestPasskeys(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	store := database.NewStore(postgres.API)
	owner := db.New(postgres.Owner)

	appURL, err := url.Parse("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	server := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    store,
		Auth:     db.New(postgres.Auth),
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
		Logger:   slog.New(slog.NewJSONHandler(logs, nil)),
	})

	// Ana sets the organization up, and Bo joins it.
	ana := newBrowser(t, server.URL)
	setupToken, setupHash := auth.NewToken()
	err = store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
		_, err := q.CreateSetupLink(ctx, setupHash)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "setup", ana.do(http.MethodPost, "/api/auth/setup", api.Setup{Token: setupToken, OrganizationName: "Example", Name: "Ana", Email: "ana@example.com"}, nil), http.StatusNoContent)

	var organizationID uuid.UUID
	if err := postgres.Owner.QueryRow(ctx, "SELECT id FROM organizations").Scan(&organizationID); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: "bo@example.com", Name: "Bo", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	signInWithLink := func(b *browser, email string) {
		t.Helper()

		token, hash := auth.NewToken()
		if _, err := owner.CreateLoginLink(ctx, db.CreateLoginLinkParams{LinkHash: hash, Email: email}); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, "sign in as "+email, b.do(http.MethodPost, "/api/auth/link", api.LinkSignIn{Token: token}, nil), http.StatusNoContent)
	}

	stranger := newBrowser(t, server.URL)
	wantProblem(t, "start adding a passkey signed out", stranger.do(http.MethodPost, "/api/me/passkeys/options", nil, nil), http.StatusUnauthorized, api.NotSignedIn)
	wantProblem(t, "list passkeys signed out", stranger.do(http.MethodGet, "/api/me/passkeys", nil, nil), http.StatusUnauthorized, api.NotSignedIn)

	// Ana adds a passkey from her laptop.
	laptop := newAuthenticator()
	startRegistration := func(b *browser) string {
		t.Helper()

		got := b.do(http.MethodPost, "/api/me/passkeys/options", nil, nil)
		wantStatus(t, "start adding a passkey", got, http.StatusOK)
		return got.body
	}
	name := " Laptop "
	options := startRegistration(ana)
	response := laptop.create(t, options)

	wantProblem(t, "add a passkey with a bad name", ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Name: new("\u202eevil"), Credential: response}, nil), http.StatusBadRequest, "cannot be used")

	got := ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Name: &name, Credential: response}, nil)
	wantStatus(t, "add a passkey", got, http.StatusCreated)
	var created api.Passkey
	if err := json.Unmarshal([]byte(got.body), &created); err != nil {
		t.Fatal(err)
	}
	if created.Name != "Laptop" || !created.Synced || created.LastUsedAt != nil {
		t.Errorf("created %+v, want a synced, unused passkey named Laptop", created)
	}

	wantProblem(t, "the same registration again", ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Name: &name, Credential: response}, nil), http.StatusForbidden, "took too long")

	startRegistration(ana)
	wantProblem(t, "a response to another registration", ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Credential: response}, nil), http.StatusForbidden, "could not be verified")

	again := laptop.create(t, startRegistration(ana))
	wantProblem(t, "the laptop's passkey again", ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Credential: again}, nil),
		http.StatusConflict, "already registered")
	wantProblem(t, "the refused registration again", ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Credential: again}, nil),
		http.StatusForbidden, "took too long")

	// Renaming, and what Bo can do to Ana's passkey.
	got = ana.do(http.MethodPatch, "/api/me/passkeys/"+created.Id.String(), api.PasskeyChange{Name: "Work laptop"}, nil)
	wantStatus(t, "rename", got, http.StatusOK)
	if !strings.Contains(got.body, `"name":"Work laptop"`) {
		t.Errorf("rename returned %s", got.body)
	}
	wantProblem(t, "rename to nothing", ana.do(http.MethodPatch, "/api/me/passkeys/"+created.Id.String(), api.PasskeyChange{Name: "  "}, nil), http.StatusBadRequest, "1 to 100 characters")
	wantStatus(t, "rename with a bad id", ana.do(http.MethodPatch, "/api/me/passkeys/not-a-uuid", api.PasskeyChange{Name: "x"}, nil), http.StatusBadRequest)

	bo := newBrowser(t, server.URL)
	signInWithLink(bo, "bo@example.com")
	wantProblem(t, "Bo renames Ana's passkey", bo.do(http.MethodPatch, "/api/me/passkeys/"+created.Id.String(), api.PasskeyChange{Name: "Mine"}, nil), http.StatusNotFound, "no passkey")
	wantProblem(t, "Bo deletes Ana's passkey", bo.do(http.MethodDelete, "/api/me/passkeys/"+created.Id.String(), nil, nil), http.StatusNotFound, "no passkey")
	if got := bo.do(http.MethodGet, "/api/me/passkeys", nil, nil); got.status != http.StatusOK || got.body != "[]\n" {
		t.Errorf("Bo's passkeys: %d %s, want an empty list", got.status, got.body)
	}

	// Ana signs in with the passkey on a computer where Bo was signed in.
	signIn := func(b *browser, a *authenticator) result {
		t.Helper()

		got := b.do(http.MethodPost, "/api/auth/passkey/options", nil, nil)
		wantStatus(t, "start a passkey sign-in", got, http.StatusOK)
		return b.do(http.MethodPost, "/api/auth/passkey", a.get(t, got.body), nil)
	}

	got = bo.do(http.MethodPost, "/api/auth/passkey/options", nil, nil)
	wantStatus(t, "start a passkey sign-in", got, http.StatusOK)
	cookie := got.header.Get("Set-Cookie")
	for _, part := range []string{"passkey=", "Path=/", "Max-Age=300", "HttpOnly", "SameSite=Strict"} {
		if !strings.Contains(cookie, part) {
			t.Errorf("Set-Cookie = %q, want it to contain %q", cookie, part)
		}
	}
	boSession := bo.sessionCookie()
	signInResponse := laptop.get(t, got.body)

	wantProblem(t, "finish in a browser that did not start it", stranger.do(http.MethodPost, "/api/auth/passkey", signInResponse, nil), http.StatusForbidden, "another browser")
	wantProblem(t, "finish from another site", bo.do(http.MethodPost, "/api/auth/passkey", signInResponse, map[string]string{"Sec-Fetch-Site": "cross-site"}), http.StatusForbidden, "app's own pages")

	wantStatus(t, "sign in with the passkey", bo.do(http.MethodPost, "/api/auth/passkey", signInResponse, nil), http.StatusNoContent)
	got = bo.do(http.MethodGet, "/api/me", nil, nil)
	if got.status != http.StatusOK || !strings.Contains(got.body, `"email":"ana@example.com"`) {
		t.Errorf("me after the passkey sign-in: %d %s, want Ana", got.status, got.body)
	}
	if bo.sessionCookie() == boSession {
		t.Error("the passkey sign-in kept the earlier session token")
	}
	wantProblem(t, "Bo's earlier session", stranger.do(http.MethodGet, "/api/me", nil, withCookie(boSession)), http.StatusUnauthorized, api.SessionEnded)
	wantProblem(t, "the same sign-in again", bo.do(http.MethodPost, "/api/auth/passkey", signInResponse, nil), http.StatusForbidden, "expired")

	got = ana.do(http.MethodGet, "/api/me/passkeys", nil, nil)
	var passkeys []api.Passkey
	if err := json.Unmarshal([]byte(got.body), &passkeys); err != nil {
		t.Fatal(err)
	}
	if len(passkeys) != 1 || passkeys[0].LastUsedAt == nil {
		t.Errorf("Ana's passkeys %s, want one, used", got.body)
	}

	// Two tabs of one browser sign in at the same time, as both do when a sign-out in one sends both to the
	// sign-in page: each tab's sign-in works, and the browser keeps one key for them.
	tabs := newBrowser(t, server.URL)
	firstTab := tabs.do(http.MethodPost, "/api/auth/passkey/options", nil, nil)
	wantStatus(t, "start the first tab's sign-in", firstTab, http.StatusOK)
	key := tabs.cookie("passkey")
	secondTab := tabs.do(http.MethodPost, "/api/auth/passkey/options", nil, nil)
	wantStatus(t, "start the second tab's sign-in", secondTab, http.StatusOK)
	if got := tabs.cookie("passkey"); got != key {
		t.Errorf("the second sign-in replaced the browser's key %q with %q", key, got)
	}
	if cookie := secondTab.header.Get("Set-Cookie"); !strings.Contains(cookie, "Max-Age=300") {
		t.Errorf("the second sign-in's Set-Cookie = %q, want the key's 5 minutes renewed", cookie)
	}
	firstTabResponse, secondTabResponse := laptop.get(t, firstTab.body), laptop.get(t, secondTab.body)

	wantProblem(t, "finish in a browser with a key of its own", bo.do(http.MethodPost, "/api/auth/passkey", firstTabResponse, nil), http.StatusForbidden, "another browser")
	wantStatus(t, "sign in in the first tab", tabs.do(http.MethodPost, "/api/auth/passkey", firstTabResponse, nil), http.StatusNoContent)
	wantStatus(t, "sign in in the second tab", tabs.do(http.MethodPost, "/api/auth/passkey", secondTabResponse, nil), http.StatusNoContent)
	wantProblem(t, "the first tab's sign-in again", tabs.do(http.MethodPost, "/api/auth/passkey", firstTabResponse, nil), http.StatusForbidden, "expired")

	// A passkey cookie the server did not make is not kept as the browser's key.
	got = stranger.do(http.MethodPost, "/api/auth/passkey/options", nil, map[string]string{"Cookie": "passkey=chosen-by-someone-else"})
	wantStatus(t, "start a sign-in with a made-up key", got, http.StatusOK)
	if cookie := got.header.Get("Set-Cookie"); strings.Contains(cookie, "chosen-by-someone-else") || !regexp.MustCompile(`^passkey=[A-Za-z0-9_-]{43};`).MatchString(cookie) {
		t.Errorf("Set-Cookie = %q, want a new key", cookie)
	}

	// A signature counter that goes backwards still signs in, and is logged once, not at every later sign-in.
	for _, counter := range []uint32{10, 5, 20} {
		laptop.credential.Counter = counter
		wantStatus(t, fmt.Sprintf("sign in with the counter at %d", counter), signIn(newBrowser(t, server.URL), laptop), http.StatusNoContent)
	}
	warnings := 0
	for _, record := range logs.records(t) {
		if strings.Contains(fmt.Sprint(record["msg"]), "counter went backwards") {
			warnings++
		}
	}
	if warnings != 1 {
		t.Errorf("%d clone warnings logged, want 1", warnings)
	}

	elsewhere := newAuthenticator()
	elsewhere.device.Options.UserHandle = []byte("a person on another install")
	wantProblem(t, "a passkey this app does not know", signIn(stranger, elsewhere), http.StatusForbidden, "cannot sign in here")
	wantProblem(t, "a response that is not WebAuthn", stranger.do(http.MethodPost, "/api/auth/passkey", map[string]string{"id": "x"}, nil), http.StatusBadRequest, "cannot be read")

	// The most passkeys a person may have.
	_, err = postgres.Owner.Exec(ctx, `
		INSERT INTO passkeys (person_id, name, rp_id, credential_id, public_key, aaguid, sign_count, flags, transports,
			attachment, attestation_type, attestation_format, attestation_object, attestation_client_data_json)
		SELECT p.id, 'Key ' || i, 'localhost', sha256(('key ' || i)::bytea), '\x01', gen_random_uuid(), 0, 5, '{}', '',
			'none', 'none', '\x01', '\x01'
		FROM people AS p, generate_series(1, 19) AS i
		WHERE p.email = 'ana@example.com'`)
	if err != nil {
		t.Fatal(err)
	}
	wantProblem(t, "a 21st passkey", ana.do(http.MethodPost, "/api/me/passkeys/options", nil, nil), http.StatusConflict, "the most allowed")

	// A deleted passkey signs no one in, and the devices it signed in are signed out; the one deleting it stays.
	wantStatus(t, "me on the computer the passkey signed in", bo.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)
	wantStatus(t, "delete", ana.do(http.MethodDelete, "/api/me/passkeys/"+created.Id.String(), nil, nil), http.StatusNoContent)
	wantProblem(t, "me on the computer the passkey signed in, after deleting it", bo.do(http.MethodGet, "/api/me", nil, nil), http.StatusUnauthorized, api.SessionEnded)
	wantStatus(t, "me where it was deleted", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)
	wantProblem(t, "delete again", ana.do(http.MethodDelete, "/api/me/passkeys/"+created.Id.String(), nil, nil), http.StatusNotFound, "no passkey")
	wantProblem(t, "sign in with the deleted passkey", signIn(stranger, laptop), http.StatusForbidden, "cannot sign in here")

	// Signing out on every other device, as after losing one.
	lostToken, lostHash := auth.NewToken()
	if _, err := postgres.Owner.Exec(ctx, "INSERT INTO sessions (token_hash, person_id) SELECT $1, id FROM people WHERE email = 'ana@example.com'", lostHash); err != nil {
		t.Fatal(err)
	}
	wantProblem(t, "sign out other devices from another site", ana.do(http.MethodDelete, "/api/me/other-sessions", nil, map[string]string{"Sec-Fetch-Site": "cross-site"}),
		http.StatusForbidden, "app's own pages")
	got = ana.do(http.MethodDelete, "/api/me/other-sessions", nil, nil)
	if got.status != http.StatusOK || got.body != "{\"ended\":1}\n" {
		t.Errorf("sign out other devices: %d %s, want 200 and one ended", got.status, got.body)
	}
	wantProblem(t, "me on the lost device", stranger.do(http.MethodGet, "/api/me", nil, withCookie(lostToken)), http.StatusUnauthorized, api.SessionEnded)
	wantStatus(t, "me where the others were signed out", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)
	wantProblem(t, "sign out other devices signed out", stranger.do(http.MethodDelete, "/api/me/other-sessions", nil, nil), http.StatusUnauthorized, api.NotSignedIn)
}

func TestPasskeySignInStartsPerClient(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	if _, err := database.Migrate(t.Context(), postgres.Owner); err != nil {
		t.Fatal(err)
	}
	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	server := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    database.NewStore(postgres.API),
		Auth:     db.New(postgres.Auth),
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
	})

	// A script without cookies or browser headers, which the cross-origin check lets through.
	script := &browser{t: t, base: server.URL, client: &http.Client{}}
	for i := range 60 {
		if got := script.do(http.MethodPost, "/api/auth/passkey/options", nil, nil); got.status != http.StatusOK {
			t.Fatalf("start %d: status = %d (%s)", i+1, got.status, got.body)
		}
	}
	got := script.do(http.MethodPost, "/api/auth/passkey/options", nil, nil)
	wantProblem(t, "the 61st start", got, http.StatusTooManyRequests, "Too many passkey sign-ins")
	if got.header.Get("Retry-After") == "" {
		t.Error("the 429 has no Retry-After")
	}
}

// Changing passkeys needs a sign-in from the last 10 minutes, and the person hears of each change by email.
func TestChangingPasskeysNeedsARecentSignIn(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()
	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Owner.Exec(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role) SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization`)
	if err != nil {
		t.Fatal(err)
	}

	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	inbox := make(mailbox, 10)
	secret := []byte(strings.Repeat("s", 32))
	worker, err := jobs.NewClient(jobs.Config{Pool: postgres.Worker, Logger: slog.New(slog.DiscardHandler), Mail: inbox, Secret: secret, AppURL: appURL})
	if err != nil {
		t.Fatal(err)
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	if err := worker.Start(workerCtx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopWorker()
		<-worker.Stopped()
	})
	inserter, err := jobs.NewInserter()
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServerWithConfig(t, Config{
		AppURL:          appURL,
		Database:        postgres.API,
		Store:           database.NewStore(postgres.API),
		Auth:            db.New(postgres.Auth),
		Cookies:         auth.NewCookies(appURL),
		Jobs:            inserter,
		EmailCodeSecret: secret,
		Frontend:        builtFrontend,
	})
	owner := db.New(postgres.Owner)
	nextMail := func() mail.Message {
		t.Helper()
		select {
		case message := <-inbox:
			return message
		case <-time.After(15 * time.Second):
			t.Fatal("no email within 15 seconds")
			return mail.Message{}
		}
	}

	ana := newBrowser(t, server.URL)
	signInAs(t, ana, owner, "ana@example.com")
	laptop := newAuthenticator()

	// Just signed in: adding a passkey works, and Ana hears of it.
	options := ana.do(http.MethodPost, "/api/me/passkeys/options", nil, nil)
	wantStatus(t, "start adding a passkey", options, http.StatusOK)
	added := ana.do(http.MethodPost, "/api/me/passkeys", api.NewPasskey{Name: new("Laptop"), Credential: laptop.create(t, options.body)}, nil)
	wantStatus(t, "add a passkey", added, http.StatusCreated)
	var created api.Passkey
	if err := json.Unmarshal([]byte(added.body), &created); err != nil {
		t.Fatal(err)
	}
	if notice := nextMail(); notice.To != "ana@example.com" || notice.Subject != "A passkey was added to your account" || !strings.Contains(notice.Body, `"Laptop"`) {
		t.Errorf("notice: %+v", notice)
	}

	// Eleven minutes later, every change needs a new sign-in.
	if _, err := postgres.Owner.Exec(ctx, "UPDATE sessions SET created_at = now() - interval '11 minutes'"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name         string
		method, path string
		body         any
	}{
		{"start adding a passkey", http.MethodPost, "/api/me/passkeys/options", nil},
		{"add a passkey", http.MethodPost, "/api/me/passkeys", api.NewPasskey{Credential: json.RawMessage(`{}`)}},
		{"delete a passkey", http.MethodDelete, "/api/me/passkeys/" + created.Id.String(), nil},
	} {
		got := ana.do(step.method, step.path, step.body, nil)
		wantProblem(t, step.name+" with an old session", got, http.StatusForbidden, "sign-in from the last 10 minutes")
		if !strings.Contains(got.body, `"code":"sign-in-again"`) {
			t.Errorf("%s: body %s, want code sign-in-again", step.name, got.body)
		}
	}

	// Signing in again lets Ana delete it, and she hears of that too.
	signInAs(t, ana, owner, "ana@example.com")
	wantStatus(t, "delete after signing in again", ana.do(http.MethodDelete, "/api/me/passkeys/"+created.Id.String(), nil, nil), http.StatusNoContent)
	if notice := nextMail(); notice.Subject != "A passkey was removed from your account" || !strings.Contains(notice.Body, `"Laptop"`) {
		t.Errorf("notice: %+v", notice)
	}
}

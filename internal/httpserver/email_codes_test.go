package httpserver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/mail"
)

// mailbox stands in for the mail server: it hands each message it is asked to send to the test.
type mailbox chan mail.Message

func (m mailbox) Send(_ context.Context, message mail.Message) error {
	m <- message
	return nil
}

var codeInMail = regexp.MustCompile(`^(\d{6}) is your sign-in code for localhost:8080\.`)

func (m mailbox) code(t *testing.T, to string) string {
	t.Helper()

	select {
	case message := <-m:
		if message.To != to {
			t.Errorf("the code went to %q, want %q", message.To, to)
		}
		match := codeInMail.FindStringSubmatch(message.Body)
		if match == nil {
			t.Fatalf("no code in %q", message.Body)
		}
		return match[1]
	case <-time.After(15 * time.Second):
		t.Fatal("no email within 15 seconds")
		return ""
	}
}

func TestEmailCodeSignIn(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Owner.Exec(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role) SELECT id, 'Ana@Example.com', 'Ana', 'admin' FROM organization`)
	if err != nil {
		t.Fatal(err)
	}

	appURL, err := url.Parse("http://localhost:8080")
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte(strings.Repeat("s", 32))
	inbox := make(mailbox, 10)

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
	base := Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    database.NewStore(postgres.API),
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
	}
	withEmail := base
	withEmail.Jobs, withEmail.EmailCodeSecret = inserter, secret
	server := newTestServerWithConfig(t, withEmail)

	ana := newBrowser(t, server.URL)
	methods := ana.do(http.MethodGet, "/api/auth/methods", nil, nil)
	wantStatus(t, "methods", methods, http.StatusOK)
	if methods.body != `{"emailCode":true}` && methods.body != "{\"emailCode\":true}\n" {
		t.Errorf("methods = %s, want email codes on", methods.body)
	}

	wantProblem(t, "a code before asking for one", ana.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: "123456"}, nil), http.StatusGone, "no longer be used")
	wantProblem(t, "not an email address", ana.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "ana"}, nil), http.StatusBadRequest, "email address")

	wantStatus(t, "ask for a code", ana.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: " ana@example.com "}, nil), http.StatusAccepted)
	code := inbox.code(t, "Ana@Example.com")

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	wantProblem(t, "a wrong code", ana.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: wrong}, nil), http.StatusForbidden, "not right")
	wantProblem(t, "five digits", ana.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: "12345"}, nil), http.StatusBadRequest, "6-digit")

	other := newBrowser(t, server.URL)
	wantProblem(t, "the right code in another browser", other.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: code}, nil), http.StatusGone, "no longer be used")

	typed := code[:3] + " " + code[3:]
	wantStatus(t, "the right code, with a space", ana.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: typed}, nil), http.StatusNoContent)
	wantStatus(t, "me after signing in", ana.do(http.MethodGet, "/api/me", nil, nil), http.StatusOK)
	wantProblem(t, "the same code again", ana.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: code}, nil), http.StatusGone, "no longer be used")

	again := ana.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "ana@example.com"}, nil)
	wantProblem(t, "a second code within a minute", again, http.StatusTooManyRequests, "Too many codes")
	if wait, err := strconv.Atoi(again.header.Get("Retry-After")); err != nil || wait < 1 || wait > 60 {
		t.Errorf("Retry-After = %q, want the seconds left in the minute", again.header.Get("Retry-After"))
	}

	// An address that is no one's gets the same answer, and no email.
	stranger := newBrowser(t, server.URL)
	wantStatus(t, "a code for an unknown address", stranger.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "nobody@example.com"}, nil), http.StatusAccepted)
	var state string
	for deadline := time.Now().Add(15 * time.Second); state != "completed" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		err := postgres.Owner.QueryRow(ctx, `
			SELECT j.state::text FROM river_job AS j JOIN email_codes AS c ON c.id = (j.args->>'code_id')::uuid
			WHERE c.email = 'nobody@example.com'`).Scan(&state)
		if err != nil && !strings.Contains(err.Error(), "no rows") {
			t.Fatal(err)
		}
	}
	if state != "completed" {
		t.Fatalf("the job for the unknown address is %q, want completed", state)
	}
	select {
	case message := <-inbox:
		t.Errorf("an email went to %q for an address that is no one's", message.To)
	default:
	}
	// A wrong code tells nothing either: it is answered as for Ana's address.
	wantProblem(t, "a wrong code for an unknown address", stranger.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: "000001"}, nil),
		http.StatusForbidden, "not right")

	// An international domain is one address in either form: Chromium sends the ASCII form from email fields.
	if _, err := postgres.Owner.Exec(ctx, `INSERT INTO people (organization_id, email, name, role) SELECT id, 'bo@bücher.de', 'Bo', 'member' FROM organizations`); err != nil {
		t.Fatal(err)
	}
	bo := newBrowser(t, server.URL)
	wantStatus(t, "a code for an international domain in ASCII form", bo.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "bo@xn--bcher-kva.de"}, nil), http.StatusAccepted)
	boCode := inbox.code(t, "bo@bücher.de")
	wantStatus(t, "Bo's code", bo.do(http.MethodPost, "/api/auth/email-code/sign-in", api.EmailCodeSignIn{Code: boCode}, nil), http.StatusNoContent)

	// A client over its own limit cannot use up an address's limits. Behind a trusted proxy, each request names its
	// client in X-Forwarded-For.
	behindProxy := withEmail
	behindProxy.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")}
	proxied := newTestServerWithConfig(t, behindProxy)
	from := func(client string) map[string]string { return map[string]string{"X-Forwarded-For": client} }
	attacker := newBrowser(t, proxied.URL)
	for i := range 30 {
		attacker.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: fmt.Sprintf("someone-%d@example.com", i)}, from("198.51.100.66"))
	}
	wantProblem(t, "the client's 31st request", attacker.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "victim@example.com"}, from("198.51.100.66")),
		http.StatusTooManyRequests, "Too many codes")
	victim := newBrowser(t, proxied.URL)
	wantStatus(t, "the address's own request after a blocked client's", victim.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "victim@example.com"}, from("203.0.113.9")),
		http.StatusAccepted)

	// Without email, the server offers no codes. serve still passes the job inserter then, and only no secret.
	withoutEmail := base
	withoutEmail.Jobs = inserter
	noEmail := newBrowser(t, newTestServerWithConfig(t, withoutEmail).URL)
	if methods := noEmail.do(http.MethodGet, "/api/auth/methods", nil, nil); !strings.Contains(methods.body, `"emailCode":false`) {
		t.Errorf("methods without email = %s", methods.body)
	}
	wantProblem(t, "a code without email", noEmail.do(http.MethodPost, "/api/auth/email-code", api.EmailCodeRequest{Email: "ana@example.com"}, nil), http.StatusServiceUnavailable, "not set up to send email")
}

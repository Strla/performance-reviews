package jobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/mail"
)

// TestMain removes the Postgres server the package's tests share once they are done.
func TestMain(m *testing.M) {
	m.Run()
	databasetest.Stop()
}

// syncBuffer is a log destination the worker's goroutines and the test can share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The worker runs as app_worker on the migrated schema: it deletes an expired session as soon as it starts, and
// stops once its context ends.
func TestWorkerPurgesExpiredSignInsOnStart(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}

	var personID string
	err := postgres.Owner.QueryRow(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role)
		SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization
		RETURNING id::text`).Scan(&personID)
	if err != nil {
		t.Fatal(err)
	}
	expired := make([]byte, 32)
	_, _ = rand.Read(expired)
	_, err = postgres.Owner.Exec(ctx, `
		INSERT INTO sessions (token_hash, person_id, created_at, last_seen_at)
		VALUES ($1, $2, now() - interval '9 days', now() - interval '8 days')`, expired, personID)
	if err != nil {
		t.Fatal(err)
	}

	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	client, err := NewClient(Config{Pool: postgres.Worker, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}

	workerCtx, stop := context.WithCancel(ctx)
	defer stop()
	if err := client.Start(workerCtx); err != nil {
		t.Fatal(err)
	}

	var state string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		err := postgres.Owner.QueryRow(ctx, "SELECT coalesce((SELECT state::text FROM river_job WHERE kind = $1), '')",
			PurgeExpiredSignInsArgs{}.Kind()).Scan(&state)
		if err != nil {
			t.Fatal(err)
		}
		if state == "completed" {
			break
		}
	}
	if state != "completed" {
		t.Fatalf("the purge job's state = %q, want completed; logs: %s", state, logs.String())
	}

	var left bool
	if err := postgres.Owner.QueryRow(ctx, "SELECT EXISTS (SELECT FROM sessions WHERE token_hash = $1)", expired).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left {
		t.Error("the expired session is still there")
	}

	stop()
	select {
	case <-client.Stopped():
	case <-time.After(softStopTimeout + 5*time.Second):
		t.Fatal("the worker did not stop after its context ended")
	}

	if strings.Contains(logs.String(), "permission denied") || strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Errorf("the worker logged errors: %s", logs.String())
	}
}

// fakeMailer answers every Send with err, after keeping the message.
type fakeMailer struct {
	sent []mail.Message
	err  error
}

func (m *fakeMailer) Send(_ context.Context, message mail.Message) error {
	m.sent = append(m.sent, message)
	return m.err
}

// The sign-in code job sends only to an active person's open request, and lets River retry only what may pass.
func TestSendSignInCode(t *testing.T) {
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

	api := db.New(postgres.API)
	newRequest := func(email string) *river.Job[SendSignInCodeArgs] {
		t.Helper()
		hash := make([]byte, 32)
		_, _ = rand.Read(hash)
		id, err := api.CreateEmailCode(ctx, db.CreateEmailCodeParams{TokenHash: hash, Email: email})
		if err != nil {
			t.Fatal(err)
		}
		return &river.Job[SendSignInCodeArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1}, Args: SendSignInCodeArgs{CodeID: id}}
	}
	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	newWorker := func(mailer Mailer) *signInCodeWorker {
		return &signInCodeWorker{queries: db.New(postgres.Worker), mail: mailer, secret: []byte(strings.Repeat("s", 32)), appURL: appURL, logger: slog.New(slog.DiscardHandler)}
	}

	tests := []struct {
		name       string
		email      string
		mailErr    error
		noMailer   bool
		wantSent   int
		wantCancel bool
		wantRetry  bool
	}{
		{name: "an active person's address gets the code", email: "ana@example.com", wantSent: 1},
		{name: "an unknown address gets nothing", email: "nobody@example.com"},
		{name: "a server that cannot be reached is tried again", email: "ana@example.com", mailErr: &net.OpError{Op: "dial", Err: errors.New("connection refused")}, wantSent: 1, wantRetry: true},
		{name: "a refused email is not tried again", email: "ana@example.com", mailErr: errors.New("550 mailbox unavailable"), wantSent: 1, wantCancel: true},
		{name: "without email nothing can be sent", email: "ana@example.com", noMailer: true, wantCancel: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mailer := &fakeMailer{err: test.mailErr}
			worker := newWorker(mailer)
			if test.noMailer {
				worker = newWorker(nil)
			}

			err := worker.Work(ctx, newRequest(test.email))

			var cancel *river.JobCancelError
			switch {
			case test.wantCancel:
				if !errors.As(err, &cancel) {
					t.Errorf("err = %v, want the job cancelled", err)
				}
			case test.wantRetry:
				if err == nil || errors.As(err, &cancel) {
					t.Errorf("err = %v, want an error River retries", err)
				}
			case err != nil:
				t.Errorf("err = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "@") {
				t.Errorf("the error River keeps names an address: %v", err)
			}
			if len(mailer.sent) != test.wantSent {
				t.Errorf("sent %d emails, want %d", len(mailer.sent), test.wantSent)
			}
		})
	}
}

// The security notice goes to an active person, and names the passkey and what happened to it.
func TestSendSecurityNotice(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	var ana, bo uuid.UUID
	err := postgres.Owner.QueryRow(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id),
		ana AS (INSERT INTO people (organization_id, email, name, role) SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization RETURNING id),
		bo AS (INSERT INTO people (organization_id, email, name, role, status, deactivated_at) SELECT id, 'bo@example.com', 'Bo', 'member', 'deactivated', now() FROM organization RETURNING id)
		SELECT (SELECT id FROM ana), (SELECT id FROM bo)`).Scan(&ana, &bo)
	if err != nil {
		t.Fatal(err)
	}

	mailer := &fakeMailer{}
	worker := &securityNoticeWorker{queries: db.New(postgres.Worker), mail: mailer, appURL: &url.URL{Scheme: "http", Host: "localhost:8080"}, logger: slog.New(slog.DiscardHandler)}
	at := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	work := func(args SendSecurityNoticeArgs) error {
		return worker.Work(ctx, &river.Job[SendSecurityNoticeArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1}, Args: args})
	}
	notice := func(person uuid.UUID, change string) error {
		return work(SendSecurityNoticeArgs{PersonID: person, Change: change, PasskeyName: "Phone", At: at})
	}

	if err := notice(ana, PasskeyAdded); err != nil {
		t.Fatal(err)
	}
	if err := notice(ana, PasskeyRemoved); err != nil {
		t.Fatal(err)
	}
	if err := notice(bo, PasskeyAdded); err != nil {
		t.Fatal(err)
	}

	if len(mailer.sent) != 2 {
		t.Fatalf("sent %d emails, want 2, none to a deactivated person", len(mailer.sent))
	}
	added, removed := mailer.sent[0], mailer.sent[1]
	if added.To != "ana@example.com" || added.Subject != "A passkey was added to your account" || !strings.Contains(added.Body, `"Phone" was added to your account at localhost:8080, on 1 December 2026 at 09:30 UTC`) {
		t.Errorf("added: %+v", added)
	}
	if removed.Subject != "A passkey was removed from your account" || !strings.Contains(removed.Body, "http://localhost:8080/settings/security") {
		t.Errorf("removed: %+v", removed)
	}

	// A changed email address is told to the old one; becoming an admin, to the person.
	if err := work(SendSecurityNoticeArgs{PersonID: ana, Change: EmailChanged, OldEmail: "ana.old@example.com", At: at}); err != nil {
		t.Fatal(err)
	}
	if err := work(SendSecurityNoticeArgs{PersonID: ana, Change: MadeAdmin, At: at}); err != nil {
		t.Fatal(err)
	}
	if err := work(SendSecurityNoticeArgs{PersonID: bo, Change: EmailChanged, OldEmail: "bo.old@example.com", At: at}); err != nil {
		t.Fatal(err)
	}
	if len(mailer.sent) != 4 {
		t.Fatalf("sent %d emails, want 4, none for a deactivated person", len(mailer.sent))
	}
	changed, admin := mailer.sent[2], mailer.sent[3]
	if changed.To != "ana.old@example.com" || changed.Subject != "The email address of your account was changed" || !strings.Contains(changed.Body, "this one no longer signs you in") {
		t.Errorf("email changed: %+v", changed)
	}
	if admin.To != "ana@example.com" || admin.Subject != "You are now an admin" || !strings.Contains(admin.Body, "localhost:8080, on 1 December 2026 at 09:30 UTC") {
		t.Errorf("made admin: %+v", admin)
	}

	err = work(SendSecurityNoticeArgs{PersonID: ana, Change: "something-else", At: at})
	if !strings.Contains(fmt.Sprint(err), "unknown change") {
		t.Errorf("an unknown change: err = %v, want it cancelled", err)
	}
}

func TestPurgeOldAuditEvents(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()

	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Owner.Exec(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO audit_events (organization_id, at, actor_type, action, subject_type)
		SELECT id, now() - interval '400 days', 'system', 'person.updated', 'person' FROM organization
		UNION ALL SELECT id, now(), 'system', 'person.updated', 'person' FROM organization`)
	if err != nil {
		t.Fatal(err)
	}

	worker := &auditPurgeWorker{queries: db.New(postgres.Worker), logger: slog.New(slog.DiscardHandler)}
	if err := worker.Work(ctx, &river.Job[PurgeOldAuditEventsArgs]{JobRow: &rivertype.JobRow{ID: 1, Attempt: 1}}); err != nil {
		t.Fatal(err)
	}

	var old, kept int
	err = postgres.Owner.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE at < now() - interval '1 year'), count(*) FILTER (WHERE action = 'person.updated')
		FROM audit_events`).Scan(&old, &kept)
	if err != nil || old != 0 || kept != 1 {
		t.Errorf("old events %d, events kept %d, %v; want 0 and 1", old, kept, err)
	}
}

package jobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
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
	client, err := NewClient(postgres.Worker, logger)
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

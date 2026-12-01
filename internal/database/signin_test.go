package database

import (
	"crypto/rand"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

func newHash() []byte {
	hash := make([]byte, 32)
	_, _ = rand.Read(hash)

	return hash
}

func TestSetup(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)

	createSetupLink := func() ([]byte, time.Time, error) {
		link := newHash()
		var expiresAt time.Time
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			expiresAt, err = q.CreateSetupLink(ctx, link)
			return err
		})
		return link, expiresAt, err
	}

	completeSetup := func(link []byte, email string) (uuid.UUID, []byte, error) {
		session := newHash()
		var personID uuid.UUID
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			personID, err = q.CompleteSetup(ctx, db.CompleteSetupParams{
				LinkHash: link, OrganizationName: "Example", PersonName: "Ana", PersonEmail: email, SessionHash: session,
			})
			return err
		})
		return personID, session, err
	}

	organizations := func() int {
		t.Helper()

		var count int
		if err := database.Owner.QueryRow(ctx, "SELECT count(*) FROM organizations").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}

	t.Run("a setup link lasts an hour", func(t *testing.T) {
		_, expiresAt, err := createSetupLink()
		if err != nil {
			t.Fatal(err)
		}
		if until := time.Until(expiresAt); until < 59*time.Minute || until > time.Hour {
			t.Errorf("link expires in %v, want an hour", until)
		}
	})

	t.Run("a new setup link replaces the unused one before it", func(t *testing.T) {
		older, _, err := createSetupLink()
		if err != nil {
			t.Fatal(err)
		}
		newer, _, err := createSetupLink()
		if err != nil {
			t.Fatal(err)
		}

		var olderUsed, newerUsed bool
		err = database.Owner.QueryRow(ctx, `
			SELECT (SELECT used_at IS NOT NULL FROM one_time_links WHERE token_hash = $1),
				(SELECT used_at IS NOT NULL FROM one_time_links WHERE token_hash = $2)`, older, newer).Scan(&olderUsed, &newerUsed)
		if err != nil {
			t.Fatal(err)
		}
		if !olderUsed || newerUsed {
			t.Errorf("older link used up %v, newer %v; want only the older one used up", olderUsed, newerUsed)
		}
	})

	// insertSetupLink stores an unused setup link directly, as the owner, beside any other.
	insertSetupLink := func() []byte {
		t.Helper()
		hash := newHash()
		if _, err := database.Owner.Exec(ctx, "INSERT INTO one_time_links (token_hash, purpose, expires_at) VALUES ($1, 'setup', now() + interval '1 hour')", hash); err != nil {
			t.Fatal(err)
		}
		return hash
	}

	t.Run("an unknown or expired link sets nothing up", func(t *testing.T) {
		if _, _, err := completeSetup(newHash(), "ana@example.com"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("unknown link: err = %v, want no rows", err)
		}

		expired, _, err := createSetupLink()
		if err != nil {
			t.Fatal(err)
		}
		_, err = database.Owner.Exec(ctx, "UPDATE one_time_links SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 hour' WHERE token_hash = $1", expired)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := completeSetup(expired, "ana@example.com"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("expired link: err = %v, want no rows", err)
		}

		if got := organizations(); got != 0 {
			t.Fatalf("%d organizations, want 0", got)
		}
	})

	t.Run("a bad email fails the whole setup", func(t *testing.T) {
		link, _, err := createSetupLink()
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = completeSetup(link, "not-an-email")
		wantPgError(t, err, "23514", "people_email_check")

		if got := organizations(); got != 0 {
			t.Fatalf("%d organizations, want 0", got)
		}
	})

	var adminID uuid.UUID
	var adminSession []byte

	t.Run("a setup that runs while another commits loses", func(t *testing.T) {
		// Two links that both work, as two links made before this rule could.
		first, second := insertSetupLink(), insertSetupLink()

		// The first setup creates the organization and holds its transaction open.
		tx, err := database.API.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		adminSession = newHash()
		adminID, err = db.New(tx).CompleteSetup(ctx, db.CompleteSetupParams{
			LinkHash: first, OrganizationName: "Example", PersonName: "Ana", PersonEmail: "ana@example.com", SessionHash: adminSession,
		})
		if err != nil {
			t.Fatal(err)
		}

		// The second does not see the uncommitted organization, so it inserts one and waits on the index.
		done := make(chan error, 1)
		go func() {
			_, _, err := completeSetup(second, "bo@example.com")
			done <- err
		}()
		waitForLockWait(t, database)

		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("the second setup: err = %v, want no rows", err)
		}
		if got := organizations(); got != 1 {
			t.Fatalf("%d organizations, want 1", got)
		}
	})

	t.Run("the first person is an admin, signed in", func(t *testing.T) {
		var me db.GetMeRow
		err := store.AsSession(ctx, adminSession, pgx.ReadOnly, func(q *db.Queries) error {
			var err error
			me, err = q.GetMe(ctx)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		want := db.GetMeRow{ID: adminID, Name: "Ana", Email: "ana@example.com", Role: "admin", OrganizationName: "Example"}
		if me != want {
			t.Errorf("GetMe = %+v, want %+v", me, want)
		}
	})

	t.Run("after setup, no link works and no new one is made", func(t *testing.T) {
		if _, _, err := createSetupLink(); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("new link: err = %v, want no rows", err)
		}

		if _, _, err := completeSetup(insertSetupLink(), "bo@example.com"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("unused link: err = %v, want no rows", err)
		}
	})
}

// waitForLockWait waits until a transaction in the test's database waits for a lock. pg_stat_activity lists the
// sessions of every database on the server, other tests' included.
func waitForLockWait(t *testing.T, database *databasetest.Database) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var waiting bool
		err := database.Superuser.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')").Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}

	t.Fatal("no transaction started waiting for a lock")
}

func TestSignInLinksAndSessions(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	store := NewStore(database.API)
	owner := db.New(database.Owner)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "Ana@Example.com")

	createLink := func(email string) ([]byte, error) {
		link := newHash()
		_, err := owner.CreateLoginLink(ctx, db.CreateLoginLinkParams{LinkHash: link, Email: email})
		return link, err
	}

	signIn := func(link []byte) (uuid.UUID, []byte, error) {
		session := newHash()
		var personID uuid.UUID
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			personID, err = q.SignInWithLink(ctx, db.SignInWithLinkParams{LinkHash: link, SessionHash: session})
			return err
		})
		return personID, session, err
	}

	touch := func(session []byte) (uuid.UUID, error) {
		var personID uuid.UUID
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			personID, err = q.TouchSession(ctx, session)
			return err
		})
		return personID, err
	}

	t.Run("a link signs its person in once, matching the email in any letter case", func(t *testing.T) {
		link, err := createLink("ana@EXAMPLE.com")
		if err != nil {
			t.Fatal(err)
		}

		personID, session, err := signIn(link)
		if err != nil || personID != ana.ID {
			t.Fatalf("sign in = %v, %v; want Ana", personID, err)
		}
		if got, err := touch(session); err != nil || got != ana.ID {
			t.Errorf("touch the new session = %v, %v; want Ana", got, err)
		}

		if _, _, err := signIn(link); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("second use: err = %v, want no rows", err)
		}
	})

	t.Run("a link ends the person's other sessions and links", func(t *testing.T) {
		before := startSession(t, database.Owner, ana.ID)
		other, err := createLink("ana@example.com")
		if err != nil {
			t.Fatal(err)
		}
		link, err := createLink("ana@example.com")
		if err != nil {
			t.Fatal(err)
		}

		if _, _, err := signIn(link); err != nil {
			t.Fatal(err)
		}
		if _, err := touch(before); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("the earlier session: err = %v, want no rows", err)
		}
		if _, _, err := signIn(other); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("the other link: err = %v, want no rows", err)
		}
	})

	t.Run("no link for an unknown email", func(t *testing.T) {
		if _, err := createLink("nobody@example.com"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want no rows", err)
		}
	})

	t.Run("an expired link signs no one in", func(t *testing.T) {
		link, err := createLink("ana@example.com")
		if err != nil {
			t.Fatal(err)
		}
		_, err = database.Owner.Exec(ctx, "UPDATE one_time_links SET created_at = now() - interval '1 hour', expires_at = now() - interval '1 minute' WHERE token_hash = $1", link)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := signIn(link); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("err = %v, want no rows", err)
		}
	})

	t.Run("a session records its use at most every 5 minutes", func(t *testing.T) {
		session := startSession(t, database.Owner, ana.ID)
		lastSeen := func() time.Time {
			t.Helper()

			var at time.Time
			if err := database.Owner.QueryRow(ctx, "SELECT last_seen_at FROM sessions WHERE token_hash = $1", session).Scan(&at); err != nil {
				t.Fatal(err)
			}
			return at
		}
		setLastSeen := func(ago string) {
			t.Helper()

			if _, err := database.Owner.Exec(ctx, "UPDATE sessions SET last_seen_at = now() - $2::interval WHERE token_hash = $1", session, ago); err != nil {
				t.Fatal(err)
			}
		}

		setLastSeen("4 minutes")
		before := lastSeen()
		if _, err := touch(session); err != nil {
			t.Fatal(err)
		}
		if !lastSeen().Equal(before) {
			t.Error("a session used 4 minutes ago was written again")
		}

		setLastSeen("6 minutes")
		if _, err := touch(session); err != nil {
			t.Fatal(err)
		}
		if since := time.Since(lastSeen()); since > time.Minute {
			t.Errorf("a session used 6 minutes ago was not updated: last seen %v ago", since)
		}
	})

	t.Run("sessions end after 7 idle days, after 30 days, and when ended", func(t *testing.T) {
		idle := startSession(t, database.Owner, ana.ID)
		if _, err := database.Owner.Exec(ctx, "UPDATE sessions SET last_seen_at = now() - interval '7 days 1 minute' WHERE token_hash = $1", idle); err != nil {
			t.Fatal(err)
		}

		old := startSession(t, database.Owner, ana.ID)
		if _, err := database.Owner.Exec(ctx, "UPDATE sessions SET created_at = now() - interval '30 days', expires_at = now() WHERE token_hash = $1", old); err != nil {
			t.Fatal(err)
		}

		var defaultLifetime time.Duration
		if err := database.Owner.QueryRow(ctx, "SELECT extract(epoch FROM expires_at - created_at)::bigint * 1000000000 FROM sessions WHERE token_hash = $1", idle).Scan(&defaultLifetime); err != nil {
			t.Fatal(err)
		}
		if defaultLifetime != 30*24*time.Hour {
			t.Errorf("a new session lasts %v, want 30 days", defaultLifetime)
		}

		ended := startSession(t, database.Owner, ana.ID)
		if err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error { return q.EndSession(ctx, ended) }); err != nil {
			t.Fatal(err)
		}

		for name, session := range map[string][]byte{"idle": idle, "30 days old": old, "ended": ended} {
			if _, err := touch(session); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("%s session: err = %v, want no rows", name, err)
			}
		}
	})

	t.Run("deactivating a person ends their sessions and links", func(t *testing.T) {
		session := startSession(t, database.Owner, ana.ID)
		link, err := createLink("ana@example.com")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", ana.ID); err != nil {
			t.Fatal(err)
		}

		if _, err := touch(session); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("session: err = %v, want no rows", err)
		}
		if _, _, err := signIn(link); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("link: err = %v, want no rows", err)
		}
		if _, err := createLink("ana@example.com"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("new link: err = %v, want no rows", err)
		}

		// Ended, not only refused: reactivating her brings neither back.
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'active', deactivated_at = NULL WHERE id = $1", ana.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := touch(session); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("session after reactivation: err = %v, want no rows", err)
		}
		if _, _, err := signIn(link); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("link after reactivation: err = %v, want no rows", err)
		}
	})
}

func TestPurgeExpiredSignIns(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	worker := db.New(database.Worker)

	organizationID := createOrganization(t, database.Owner, "Example")
	ana := createPerson(t, database.Owner, organizationID, "ana@example.com")
	bo := createPerson(t, database.Owner, organizationID, "bo@example.com")
	if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", bo.ID); err != nil {
		t.Fatal(err)
	}

	insert := func(statement string, args ...any) []byte {
		t.Helper()
		hash := newHash()
		if _, err := database.Owner.Exec(ctx, statement, append([]any{hash}, args...)...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
		return hash
	}

	live := map[string][]byte{
		"session":  insert("INSERT INTO sessions (token_hash, person_id) VALUES ($1, $2)", ana.ID),
		"link":     insert("INSERT INTO one_time_links (token_hash, purpose, person_id, expires_at) VALUES ($1, 'login', $2, now() + interval '15 minutes')", ana.ID),
		"ceremony": insert("INSERT INTO passkey_ceremonies (token_hash, session_data) VALUES ($1, '{}')"),
	}
	for _, expired := range []struct {
		name, statement string
		person          uuid.UUID
	}{
		{"idle session", "INSERT INTO sessions (token_hash, person_id, created_at, last_seen_at) VALUES ($1, $2, now() - interval '9 days', now() - interval '8 days')", ana.ID},
		{"session past 30 days", "INSERT INTO sessions (token_hash, person_id, created_at, expires_at) VALUES ($1, $2, now() - interval '31 days', now() - interval '1 day')", ana.ID},
		{"session of a deactivated person", "INSERT INTO sessions (token_hash, person_id) VALUES ($1, $2)", bo.ID},
		{"used link", "INSERT INTO one_time_links (token_hash, purpose, person_id, expires_at, used_at) VALUES ($1, 'login', $2, now() + interval '15 minutes', now())", ana.ID},
		{"expired link", "INSERT INTO one_time_links (token_hash, purpose, person_id, created_at, expires_at) VALUES ($1, 'login', $2, now() - interval '2 hours', now() - interval '1 hour')", ana.ID},
		{"expired passkey ceremony", "INSERT INTO passkey_ceremonies (token_hash, person_id, session_data, created_at, expires_at) VALUES ($1, $2, '{}', now() - interval '10 minutes', now() - interval '5 minutes')", ana.ID},
	} {
		if _, err := database.Owner.Exec(ctx, expired.statement, newHash(), expired.person); err != nil {
			t.Fatalf("%s: %v", expired.name, err)
		}
	}

	purged, err := worker.PurgeExpiredSignIns(ctx)
	if err != nil || purged != 6 {
		t.Fatalf("PurgeExpiredSignIns as app_worker = %d, %v; want 6", purged, err)
	}

	for name, query := range map[string]string{
		"session":  "SELECT count(*) FROM sessions",
		"link":     "SELECT count(*) FROM one_time_links",
		"ceremony": "SELECT count(*) FROM passkey_ceremonies",
	} {
		var left int
		if err := database.Owner.QueryRow(ctx, query).Scan(&left); err != nil {
			t.Fatal(err)
		}
		var kept bool
		table := map[string]string{"session": "sessions", "link": "one_time_links", "ceremony": "passkey_ceremonies"}[name]
		if err := database.Owner.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+table+" WHERE token_hash = $1)", live[name]).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if left != 1 || !kept {
			t.Errorf("%s: %d rows left, live one kept %v; want only the live one", name, left, kept)
		}
	}

	if purged, err := worker.PurgeExpiredSignIns(ctx); err != nil || purged != 0 {
		t.Errorf("a second run = %d, %v; want 0", purged, err)
	}
}

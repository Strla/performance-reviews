package database

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

// migrated starts a database and applies every migration.
func migrated(t *testing.T) *databasetest.Database {
	t.Helper()

	database := databasetest.Start(t)
	if _, err := Migrate(t.Context(), database.Owner); err != nil {
		t.Fatal(err)
	}

	return database
}

func createOrganization(t *testing.T, owner *pgxpool.Pool, name string) uuid.UUID {
	t.Helper()

	var id uuid.UUID
	if err := owner.QueryRow(t.Context(), "INSERT INTO organizations (name) VALUES ($1) RETURNING id", name).Scan(&id); err != nil {
		t.Fatal(err)
	}

	return id
}

func createPerson(t *testing.T, owner *pgxpool.Pool, organizationID uuid.UUID, email string) db.Person {
	t.Helper()

	person, err := db.New(owner).CreatePerson(t.Context(), db.CreatePersonParams{OrganizationID: organizationID, Email: email, Name: "Test", Role: "member"})
	if err != nil {
		t.Fatal(err)
	}

	return person
}

// startSession signs personID in, as sign-in would, and returns the session's token hash.
func startSession(t *testing.T, owner *pgxpool.Pool, personID uuid.UUID) []byte {
	t.Helper()

	hash := make([]byte, 32)
	_, _ = rand.Read(hash)

	if _, err := owner.Exec(t.Context(), "INSERT INTO sessions (token_hash, person_id) VALUES ($1, $2)", hash, personID); err != nil {
		t.Fatal(err)
	}

	return hash
}

func wantPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()

	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		t.Fatalf("err = %v, want a Postgres error %s", err, code)
	}
	if pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("err = %s on %q (%s), want %s on %q", pgErr.Code, pgErr.ConstraintName, pgErr.Message, code, constraint)
	}
}

func TestPeople(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()

	organizationID := createOrganization(t, database.Owner, "Example")
	owner := db.New(database.Owner)

	createPerson := func(email, role string) (db.Person, error) {
		return owner.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: email, Name: "Ana", Role: role})
	}

	ana, err := createPerson("Ana@Example.com", "admin")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a new person gets a time-ordered id and defaults", func(t *testing.T) {
		if version := ana.ID[6] >> 4; version != 7 {
			t.Errorf("id version = %d, want 7", version)
		}
		if ana.Status != "active" || ana.CreatedAt.IsZero() || time.Since(ana.CreatedAt) > time.Minute {
			t.Errorf("person = %+v, want status active and a recent created_at", ana)
		}
	})

	t.Run("email lookups ignore letter case", func(t *testing.T) {
		found, err := owner.GetPersonByEmail(ctx, db.GetPersonByEmailParams{OrganizationID: organizationID, Email: "ana@EXAMPLE.com"})
		if err != nil || found.ID != ana.ID {
			t.Fatalf("GetPersonByEmail = %v, %v; want %v", found.ID, err, ana.ID)
		}
	})

	t.Run("the same email in another letter case is rejected", func(t *testing.T) {
		_, err := createPerson("ANA@example.com", "member")
		wantPgError(t, err, "23505", "people_organization_email_key")
	})

	t.Run("constraints reject a bad role and a bad email", func(t *testing.T) {
		_, err := createPerson("bo@example.com", "owner")
		wantPgError(t, err, "23514", "people_role_check")

		_, err = createPerson("not-an-email", "member")
		wantPgError(t, err, "23514", "people_email_check")
	})

	t.Run("an install has one organization", func(t *testing.T) {
		_, err := database.Owner.Exec(ctx, "INSERT INTO organizations (name) VALUES ('Second')")
		wantPgError(t, err, "23505", "organizations_single_row")
	})
}

func TestStore(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()

	ana := createPerson(t, database.Owner, createOrganization(t, database.Owner, "Example"), "ana@example.com")
	session := startSession(t, database.Owner, ana.ID)
	store := NewStore(database.API)

	sessionWorks := func() bool {
		t.Helper()

		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.TouchSession(ctx, session)
			return err
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}

		return err == nil
	}

	t.Run("AsSession runs as the session's person", func(t *testing.T) {
		var me db.GetMeRow
		err := store.AsSession(ctx, session, pgx.ReadOnly, func(q *db.Queries) error {
			var err error
			me, err = q.GetMe(ctx)
			return err
		})
		if err != nil || me.ID != ana.ID || me.OrganizationName != "Example" {
			t.Fatalf("GetMe = %+v, %v; want Ana in Example", me, err)
		}
	})

	t.Run("a read-only transaction cannot write", func(t *testing.T) {
		err := store.AsSession(ctx, session, pgx.ReadOnly, func(q *db.Queries) error {
			return q.EndSession(ctx, session)
		})
		wantPgError(t, err, "25006", "")
	})

	t.Run("an error rolls the transaction back", func(t *testing.T) {
		stop := errors.New("stop")
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			if err := q.EndSession(ctx, session); err != nil {
				return err
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatalf("err = %v, want the function's error", err)
		}
		if !sessionWorks() {
			t.Fatal("the session ended although the transaction was rolled back")
		}
	})

	t.Run("AsSession needs a session", func(t *testing.T) {
		err := store.AsSession(ctx, nil, pgx.ReadOnly, func(*db.Queries) error { return nil })
		if err == nil {
			t.Fatal("AsSession with no session succeeded")
		}
	})
}

func TestRowLevelSecurity(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()

	// Two organizations, which v1 does not allow, to show that the policies would keep them apart.
	if _, err := database.Owner.Exec(ctx, "DROP INDEX organizations_single_row"); err != nil {
		t.Fatal(err)
	}
	example, other := createOrganization(t, database.Owner, "Example"), createOrganization(t, database.Owner, "Other")
	ana := createPerson(t, database.Owner, example, "ana@example.com")
	bo := createPerson(t, database.Owner, example, "bo@example.com")
	createPerson(t, database.Owner, other, "cy@other.example")
	anaSession, boSession := startSession(t, database.Owner, ana.ID), startSession(t, database.Owner, bo.ID)

	setup := []string{
		"CREATE TABLE notes (owner_id uuid NOT NULL)",
		"ALTER TABLE notes ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY notes_owner ON notes USING (owner_id = (SELECT current_person_id()))",
		"GRANT SELECT ON notes TO app_api",
	}
	for _, statement := range setup {
		if _, err := database.Owner.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if _, err := database.Owner.Exec(ctx, "INSERT INTO notes VALUES ($1), ($1), ($2)", ana.ID, bo.ID); err != nil {
		t.Fatal(err)
	}

	// One connection, so every transaction below reuses the connection of the one before it.
	apiURL, err := url.Parse(database.RoleURL(t, "app_api"))
	if err != nil {
		t.Fatal(err)
	}
	query := apiURL.Query()
	query.Set("pool_max_conns", "1")
	apiURL.RawQuery = query.Encode()
	store := NewStore(databasetest.Open(t, apiURL.String()))

	count := func(session []byte, table string) int {
		t.Helper()

		var count int
		err := store.inTransaction(ctx, hex.EncodeToString(session), pgx.ReadOnly, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count)
		})
		if err != nil {
			t.Fatalf("count %s: %v", table, err)
		}

		return count
	}

	steps := []struct {
		name    string
		session []byte
		notes   int
		people  int
	}{
		{name: "no session on a fresh connection", session: nil, notes: 0, people: 0},
		{name: "Ana", session: anaSession, notes: 2, people: 2},
		{name: "Bo, on the connection Ana used", session: boSession, notes: 1, people: 2},
		{name: "no session after one was used", session: nil, notes: 0, people: 0},
	}
	for _, step := range steps {
		if got := count(step.session, "notes"); got != step.notes {
			t.Errorf("%s: %d notes visible, want %d", step.name, got, step.notes)
		}
		if got := count(step.session, "people"); got != step.people {
			t.Errorf("%s: %d people visible, want %d", step.name, got, step.people)
		}
		if got := count(step.session, "organizations"); got != min(step.people, 1) {
			t.Errorf("%s: %d organizations visible, want %d", step.name, got, min(step.people, 1))
		}
	}

	t.Run("the session ends with its transaction, also for queries outside the Store", func(t *testing.T) {
		if err := store.AsSession(ctx, anaSession, pgx.ReadOnly, func(*db.Queries) error { return nil }); err != nil {
			t.Fatal(err)
		}

		// The same connection, as the only one in the pool, used directly rather than through the Store.
		var setting string
		if err := store.pool.QueryRow(ctx, "SELECT current_setting('app.session_token_hash', true)").Scan(&setting); err != nil {
			t.Fatal(err)
		}
		if setting != "" {
			t.Errorf("app.session_token_hash after the transaction = %q, want it empty", setting)
		}
	})

	t.Run("a session-level setting does not reach a transaction without a session", func(t *testing.T) {
		if _, err := store.pool.Exec(ctx, "SELECT set_config('app.session_token_hash', $1, false)", hex.EncodeToString(anaSession)); err != nil {
			t.Fatal(err)
		}
		if got := count(nil, "notes"); got != 0 {
			t.Errorf("%d notes visible, want 0", got)
		}
	})

	t.Run("an ended session or a deactivated person sees nothing", func(t *testing.T) {
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET status = 'deactivated', deactivated_at = now() WHERE id = $1", bo.ID); err != nil {
			t.Fatal(err)
		}
		if got := count(boSession, "notes"); got != 0 {
			t.Errorf("deactivated Bo: %d notes visible, want 0", got)
		}

		if _, err := database.Owner.Exec(ctx, "UPDATE sessions SET expires_at = now() WHERE token_hash = $1", anaSession); err != nil {
			t.Fatal(err)
		}
		if got := count(anaSession, "notes"); got != 0 {
			t.Errorf("Ana's expired session: %d notes visible, want 0", got)
		}
	})

	t.Run("app_api cannot read sessions or links, or write people", func(t *testing.T) {
		statements := []string{
			"SELECT count(*) FROM sessions",
			"SELECT count(*) FROM one_time_links",
			"SELECT session_person_id('\\x00')",
		}
		for _, statement := range statements {
			_, err := database.API.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s: err = %v, want permission denied", statement, err)
			}
		}

		// Admins write people, so app_api may; without an admin's session, row-level security refuses.
		_, err := database.API.Exec(ctx, "INSERT INTO people (organization_id, email, name) VALUES ($1, 'x@example.com', 'X')", example)
		wantRowLevelSecurityRefusal(t, err)
		tag, err := database.API.Exec(ctx, "UPDATE people SET role = 'admin'")
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("UPDATE people without a session: %d rows, %v; want none", tag.RowsAffected(), err)
		}
	})

	t.Run("an admin changes people, departments and the audit log only in their own organization", func(t *testing.T) {
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET role = 'admin' WHERE id = $1", ana.ID); err != nil {
			t.Fatal(err)
		}
		session := startSession(t, database.Owner, ana.ID)
		statements := map[string]string{
			"add a person there":     "INSERT INTO people (organization_id, email, name) VALUES ($1, 'x@other.example', 'X')",
			"add a department there": "INSERT INTO departments (organization_id, name) VALUES ($1, 'Sales')",
			"write its audit log":    "INSERT INTO audit_events (organization_id, actor_type, actor_id, action, subject_type) VALUES ($1, 'person', current_person_id(), 'person.created', 'person')",
		}
		for step, statement := range statements {
			err := store.AsSessionTx(ctx, session, pgx.ReadWrite, func(_ *db.Queries, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, statement, other)
				return err
			})
			pgErr, ok := errors.AsType[*pgconn.PgError](err)
			if !ok || pgErr.Code != "42501" {
				t.Errorf("%s: err = %v, want a row-level security refusal", step, err)
			}
		}

		var changed int64
		err := store.AsSessionTx(ctx, session, pgx.ReadWrite, func(_ *db.Queries, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, "UPDATE people SET name = 'Changed' WHERE organization_id = $1", other)
			changed = tag.RowsAffected()
			return err
		})
		if err != nil || changed != 0 {
			t.Errorf("change people there: %d rows, %v; want none", changed, err)
		}
	})
}

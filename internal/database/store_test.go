package database

import (
	"errors"
	"net/url"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/strla/performance-reviews/internal/database/db"
)

func createOrganization(t *testing.T, database *testDatabase) uuid.UUID {
	t.Helper()

	var id uuid.UUID
	if err := database.owner.QueryRow(t.Context(), "INSERT INTO organizations (name) VALUES ('Example') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}

	return id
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
	database := startPostgres(t)
	ctx := t.Context()

	if err := Migrate(ctx, database.owner); err != nil {
		t.Fatal(err)
	}
	organizationID := createOrganization(t, database)
	store := NewStore(database.api)

	createPerson := func(email, role string) (db.Person, error) {
		var person db.Person
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			var err error
			person, err = q.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: email, Name: "Ana", Role: role})
			return err
		})
		return person, err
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
		var found db.Person
		err := store.Anonymous(ctx, pgx.ReadOnly, func(q *db.Queries) error {
			var err error
			found, err = q.GetPersonByEmail(ctx, db.GetPersonByEmailParams{OrganizationID: organizationID, Email: "ana@EXAMPLE.com"})
			return err
		})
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

	t.Run("a read-only transaction cannot write", func(t *testing.T) {
		err := store.AsPerson(ctx, ana.ID, pgx.ReadOnly, func(q *db.Queries) error {
			_, err := q.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: "cy@example.com", Name: "Cy", Role: "member"})
			return err
		})
		wantPgError(t, err, "25006", "")
	})

	t.Run("an error rolls the transaction back", func(t *testing.T) {
		stop := errors.New("stop")
		err := store.Anonymous(ctx, pgx.ReadWrite, func(q *db.Queries) error {
			if _, err := q.CreatePerson(ctx, db.CreatePersonParams{OrganizationID: organizationID, Email: "dee@example.com", Name: "Dee", Role: "member"}); err != nil {
				return err
			}
			return stop
		})
		if !errors.Is(err, stop) {
			t.Fatalf("err = %v, want the function's error", err)
		}

		err = store.Anonymous(ctx, pgx.ReadOnly, func(q *db.Queries) error {
			_, err := q.GetPersonByEmail(ctx, db.GetPersonByEmailParams{OrganizationID: organizationID, Email: "dee@example.com"})
			return err
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("err = %v, want no rows after the rollback", err)
		}
	})

	t.Run("AsPerson needs a person", func(t *testing.T) {
		err := store.AsPerson(ctx, uuid.Nil(), pgx.ReadOnly, func(*db.Queries) error { return nil })
		if err == nil {
			t.Fatal("AsPerson with no person succeeded")
		}
	})
}

func TestCurrentPersonForRowLevelSecurity(t *testing.T) {
	t.Parallel()
	database := startPostgres(t)
	ctx := t.Context()

	if err := Migrate(ctx, database.owner); err != nil {
		t.Fatal(err)
	}

	ana, bo := uuid.NewV7(), uuid.NewV7()
	setup := []string{
		"CREATE TABLE notes (owner_id uuid NOT NULL)",
		"ALTER TABLE notes ENABLE ROW LEVEL SECURITY",
		"CREATE POLICY notes_owner ON notes USING (owner_id = (SELECT current_person_id()))",
		"GRANT SELECT ON notes TO app_api",
	}
	for _, statement := range setup {
		if _, err := database.owner.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if _, err := database.owner.Exec(ctx, "INSERT INTO notes VALUES ($1), ($1), ($2)", ana, bo); err != nil {
		t.Fatal(err)
	}

	// One connection, so every transaction below reuses the connection of the one before it.
	apiURL, err := url.Parse(roleURL(t, database.superuserURL, "app_api"))
	if err != nil {
		t.Fatal(err)
	}
	query := apiURL.Query()
	query.Set("pool_max_conns", "1")
	apiURL.RawQuery = query.Encode()
	store := NewStore(openPool(t, apiURL.String()))

	visibleNotes := func(person *uuid.UUID) int {
		t.Helper()

		var count int
		err := store.inTransaction(ctx, person, pgx.ReadOnly, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM notes").Scan(&count)
		})
		if err != nil {
			t.Fatalf("count notes as %v: %v", person, err)
		}

		return count
	}

	steps := []struct {
		name   string
		person *uuid.UUID
		want   int
	}{
		{name: "no person on a fresh connection", person: nil, want: 0},
		{name: "Ana", person: &ana, want: 2},
		{name: "Bo, on the connection Ana used", person: &bo, want: 1},
		{name: "no person after the setting was used", person: nil, want: 0},
	}
	for _, step := range steps {
		if got := visibleNotes(step.person); got != step.want {
			t.Errorf("%s: %d notes visible, want %d", step.name, got, step.want)
		}
	}

	// A session-level setting, which the app never makes, must not reach an anonymous transaction either.
	if _, err := store.pool.Exec(ctx, "SELECT set_config('app.user_id', $1, false)", ana.String()); err != nil {
		t.Fatal(err)
	}
	if got := visibleNotes(nil); got != 0 {
		t.Errorf("no person after a session-level setting: %d notes visible, want 0", got)
	}
}

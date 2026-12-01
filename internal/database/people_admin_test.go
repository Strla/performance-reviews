package database

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

// organization is a test organization whose people are named by the part of their email before the @.
type organization struct {
	t      *testing.T
	id     uuid.UUID
	owner  *pgxpool.Pool
	people map[string]uuid.UUID
}

func newOrganization(t *testing.T, database *databasetest.Database) *organization {
	t.Helper()
	return &organization{t: t, id: createOrganization(t, database.Owner, "Example"), owner: database.Owner, people: map[string]uuid.UUID{}}
}

// add creates people with the given role, as app_owner.
func (o *organization) add(role string, names ...string) {
	o.t.Helper()
	for _, name := range names {
		person, err := db.New(o.owner).CreatePerson(o.t.Context(), db.CreatePersonParams{OrganizationID: o.id, Email: name + "@example.com", Name: name, Role: role})
		if err != nil {
			o.t.Fatal(err)
		}
		o.people[name] = person.ID
	}
}

// manage makes manager the manager of each of reports, in one statement.
func (o *organization) manage(manager string, reports ...string) error {
	ids := make([]uuid.UUID, len(reports))
	for i, report := range reports {
		ids[i] = o.people[report]
	}
	_, err := o.owner.Exec(o.t.Context(), "UPDATE people SET manager_id = $1 WHERE id = ANY ($2)", o.managerID(manager), ids)
	return err
}

func (o *organization) managerID(name string) *uuid.UUID {
	if name == "" {
		return nil
	}
	id := o.people[name]
	return &id
}

// paths returns reporting_paths as "manager > report depth" lines, sorted, by name.
func (o *organization) paths() []string {
	o.t.Helper()
	rows, err := o.owner.Query(o.t.Context(), `
		SELECT split_part(a.email, '@', 1) || ' > ' || split_part(d.email, '@', 1) || ' ' || rp.depth
		FROM reporting_paths AS rp
		JOIN people AS a ON a.id = rp.ancestor_id
		JOIN people AS d ON d.id = rp.descendant_id
		ORDER BY 1`)
	if err != nil {
		o.t.Fatal(err)
	}
	paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		o.t.Fatal(err)
	}
	return paths
}

// wantPathsMatchManagers checks reporting_paths against the paths computed from people.manager_id from scratch.
func (o *organization) wantPathsMatchManagers() {
	o.t.Helper()
	var mismatches int
	err := o.owner.QueryRow(o.t.Context(), `
		WITH RECURSIVE truth (organization_id, ancestor_id, descendant_id, depth) AS (
			SELECT organization_id, manager_id, id, 1 FROM people WHERE manager_id IS NOT NULL
			UNION ALL
			SELECT t.organization_id, p.manager_id, t.descendant_id, t.depth + 1
			FROM truth AS t JOIN people AS p ON p.id = t.ancestor_id
			WHERE p.manager_id IS NOT NULL
		)
		SELECT count(*) FROM (
			(SELECT * FROM truth EXCEPT SELECT organization_id, ancestor_id, descendant_id, depth FROM reporting_paths)
			UNION ALL
			(SELECT organization_id, ancestor_id, descendant_id, depth FROM reporting_paths EXCEPT SELECT * FROM truth)
		) AS differences`).Scan(&mismatches)
	if err != nil {
		o.t.Fatal(err)
	}
	if mismatches != 0 {
		o.t.Errorf("reporting_paths differs from the managers in %d rows: %q", mismatches, o.paths())
	}
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("paths =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReportingLines(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	org := newOrganization(t, database)
	org.add("admin", "ana")
	org.add("member", "bo", "cy", "di", "ed")

	if err := org.manage("ana", "bo", "ed"); err != nil {
		t.Fatal(err)
	}
	if err := org.manage("bo", "cy"); err != nil {
		t.Fatal(err)
	}
	if err := org.manage("cy", "di"); err != nil {
		t.Fatal(err)
	}
	wantLines(t, org.paths(),
		"ana > bo 1", "ana > cy 2", "ana > di 3", "ana > ed 1",
		"bo > cy 1", "bo > di 2",
		"cy > di 1",
	)
	org.wantPathsMatchManagers()

	t.Run("moving a manager moves everyone below them", func(t *testing.T) {
		if err := org.manage("ed", "cy"); err != nil {
			t.Fatal(err)
		}
		wantLines(t, org.paths(),
			"ana > bo 1", "ana > cy 2", "ana > di 3", "ana > ed 1",
			"cy > di 1",
			"ed > cy 1", "ed > di 2",
		)
		org.wantPathsMatchManagers()
	})

	t.Run("one statement can rebuild a chain in any order", func(t *testing.T) {
		// di under bo and bo under ed, written in one statement.
		_, err := org.owner.Exec(t.Context(), `
			UPDATE people AS p SET manager_id = v.manager_id
			FROM (VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)) AS v (id, manager_id)
			WHERE p.id = v.id`, org.people["di"], org.people["bo"], org.people["bo"], org.people["ed"])
		if err != nil {
			t.Fatal(err)
		}
		org.wantPathsMatchManagers()
		if paths := org.paths(); !containsLine(paths, "ana > di 3") || !containsLine(paths, "ed > di 2") {
			t.Errorf("paths = %q, want di three levels below ana and two below ed", paths)
		}
	})

	t.Run("clearing a manager makes the person top-level", func(t *testing.T) {
		if err := org.manage("", "ed"); err != nil {
			t.Fatal(err)
		}
		org.wantPathsMatchManagers()
		if containsLine(org.paths(), "ana > ed 1") {
			t.Errorf("ed still reports to ana: %q", org.paths())
		}
	})

	t.Run("a cycle is refused", func(t *testing.T) {
		// ed > bo > di; making ed report to di would close the loop.
		err := org.manage("di", "ed")
		wantPgError(t, err, "23514", "people_manager_cycle")
		org.wantPathsMatchManagers()
	})

	t.Run("a person cannot manage themself", func(t *testing.T) {
		err := org.manage("ana", "ana")
		wantPgError(t, err, "23514", "people_manager_not_self")
	})

	t.Run("new people with managers get their paths, also when they reference each other", func(t *testing.T) {
		// One statement adds fay under an existing manager and gus under fay, listed first.
		_, err := org.owner.Exec(t.Context(), `
			WITH ids AS (SELECT uuidv7() AS fay, uuidv7() AS gus)
			INSERT INTO people (id, organization_id, email, name, manager_id)
			SELECT gus, $1::uuid, 'gus@example.com', 'gus', fay FROM ids
			UNION ALL
			SELECT fay, $1::uuid, 'fay@example.com', 'fay', $2::uuid FROM ids`, org.id, org.people["ana"])
		if err != nil {
			t.Fatal(err)
		}
		org.wantPathsMatchManagers()
		if paths := org.paths(); !containsLine(paths, "ana > gus 2") {
			t.Errorf("paths = %q, want gus two levels below ana", paths)
		}
	})
}

func containsLine(lines []string, line string) bool {
	return slices.Contains(lines, line)
}

// TestReportingLinesConcurrently has two transactions each make the other's person their report. Each change is fine
// alone; together they form a cycle, which the second must find after the first commits.
func TestReportingLinesConcurrently(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "pi")
	org.add("member", "qa")

	first, err := database.Owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback(ctx) }()
	if _, err := first.Exec(ctx, "UPDATE people SET manager_id = $1 WHERE id = $2", org.people["pi"], org.people["qa"]); err != nil {
		t.Fatal(err)
	}

	second := make(chan error, 1)
	go func() {
		_, err := database.Owner.Exec(context.WithoutCancel(ctx), "UPDATE people SET manager_id = $1 WHERE id = $2", org.people["qa"], org.people["pi"])
		second <- err
	}()

	waitForLockWait(t, database)
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	wantPgError(t, <-second, "23514", "people_manager_cycle")
	org.wantPathsMatchManagers()
}

func TestActiveManagers(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "ana")
	org.add("member", "bo", "cy")
	if err := org.manage("bo", "cy"); err != nil {
		t.Fatal(err)
	}
	owner := db.New(database.Owner)

	t.Run("a manager with active reports cannot be deactivated", func(t *testing.T) {
		_, err := owner.DeactivatePerson(ctx, org.people["bo"])
		wantPgError(t, err, "23514", "people_manager_active")
	})

	t.Run("after their reports move, they can", func(t *testing.T) {
		tx, err := database.Owner.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q := owner.WithTx(tx)
		if moved, err := q.MoveDirectReports(ctx, db.MoveDirectReportsParams{ManagerID: org.managerID("bo"), NewManagerID: org.managerID("ana")}); err != nil || len(moved) != 1 {
			t.Fatalf("MoveDirectReports = %d, %v; want 1", moved, err)
		}
		bo, err := q.DeactivatePerson(ctx, org.people["bo"])
		if err != nil || bo.Status != "deactivated" || bo.DeactivatedAt == nil {
			t.Fatalf("DeactivatePerson = %+v, %v", bo, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		org.wantPathsMatchManagers()
	})

	t.Run("nobody active can be given a deactivated manager", func(t *testing.T) {
		err := org.manage("bo", "cy")
		wantPgError(t, err, "23514", "people_manager_active")
	})

	t.Run("reactivating someone whose manager left clears the manager", func(t *testing.T) {
		org.add("member", "di")
		if err := org.manage("cy", "di"); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.MoveDirectReports(ctx, db.MoveDirectReportsParams{ManagerID: org.managerID("cy")}); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET manager_id = $1 WHERE id = $2", org.people["cy"], org.people["di"]); err != nil {
			t.Fatal(err)
		}
		// di leaves while still under cy, then cy leaves; di comes back.
		if _, err := owner.DeactivatePerson(ctx, org.people["di"]); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.MoveDirectReports(ctx, db.MoveDirectReportsParams{ManagerID: org.managerID("cy")}); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.DeactivatePerson(ctx, org.people["cy"]); err != nil {
			t.Fatal(err)
		}
		di, err := owner.ReactivatePerson(ctx, org.people["di"])
		if err != nil || di.Status != "active" || di.ManagerID != nil || di.DeactivatedAt != nil {
			t.Fatalf("ReactivatePerson = %+v, %v; want active without a manager", di, err)
		}
		org.wantPathsMatchManagers()
	})
}

func TestActiveAdmin(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "ana")
	owner := db.New(database.Owner)

	demote := func(exec func(context.Context, string, ...any) (pgconn.CommandTag, error), name string) error {
		_, err := exec(ctx, "UPDATE people SET role = 'member' WHERE id = $1", org.people[name])
		return err
	}

	t.Run("the last active admin cannot be demoted or deactivated", func(t *testing.T) {
		wantPgError(t, demote(database.Owner.Exec, "ana"), "23514", "people_active_admin")
		_, err := owner.DeactivatePerson(ctx, org.people["ana"])
		wantPgError(t, err, "23514", "people_active_admin")
	})

	t.Run("with another admin, they can", func(t *testing.T) {
		org.add("admin", "bo")
		if err := demote(database.Owner.Exec, "ana"); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE people SET role = 'admin' WHERE id = $1", org.people["ana"]); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("two admins demoting each other at once leave one admin", func(t *testing.T) {
		first, err := database.Owner.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = first.Rollback(ctx) }()
		if err := demote(first.Exec, "ana"); err != nil {
			t.Fatal(err)
		}

		second := make(chan error, 1)
		go func() {
			_, err := database.Owner.Exec(context.WithoutCancel(ctx), "UPDATE people SET role = 'member' WHERE id = $1", org.people["bo"])
			second <- err
		}()

		waitForLockWait(t, database)
		if err := first.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		wantPgError(t, <-second, "23514", "people_active_admin")
	})
}

func TestAdminsChangePeople(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "ana")
	org.add("member", "bo")
	store := NewStore(database.API)
	admin := startSession(t, database.Owner, org.people["ana"])
	member := startSession(t, database.Owner, org.people["bo"])

	t.Run("a member cannot add or change people, or departments", func(t *testing.T) {
		err := store.AsSession(ctx, member, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.AddPerson(ctx, db.AddPersonParams{Email: "cy@example.com", Name: "Cy", Role: "member"})
			return err
		})
		wantRowLevelSecurityRefusal(t, err)

		err = store.AsSession(ctx, member, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.UpdatePerson(ctx, db.UpdatePersonParams{ID: org.people["bo"], Email: "bo@example.com", Name: "Boss", Role: "admin"})
			return err
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("UpdatePerson as a member: err = %v, want no row changed", err)
		}

		err = store.AsSession(ctx, member, pgx.ReadWrite, func(q *db.Queries) error {
			_, err := q.AddDepartment(ctx, "Sales")
			return err
		})
		wantRowLevelSecurityRefusal(t, err)
	})

	t.Run("an admin adds and changes people and departments", func(t *testing.T) {
		err := store.AsSession(ctx, admin, pgx.ReadWrite, func(q *db.Queries) error {
			department, err := q.AddDepartment(ctx, "Sales")
			if err != nil {
				return err
			}
			cy, err := q.AddPerson(ctx, db.AddPersonParams{
				Email: "cy@example.com", Name: "Cy", Title: new("Account executive"), DepartmentID: &department.ID,
				ManagerID: org.managerID("ana"), Role: "member",
			})
			if err != nil {
				return err
			}
			if _, err := q.RenameDepartment(ctx, db.RenameDepartmentParams{ID: department.ID, Name: "Sales and marketing"}); err != nil {
				return err
			}
			if deleted, err := q.DeleteDepartment(ctx, department.ID); err != nil || deleted != 1 {
				return errors.Join(errors.New("the department was not deleted"), err)
			}
			again, err := q.GetPerson(ctx, cy.ID)
			if err != nil {
				return err
			}
			if again.DepartmentID != nil {
				t.Errorf("a deleted department's person keeps department %v, want none", again.DepartmentID)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the same department name in another letter case is refused", func(t *testing.T) {
		err := store.AsSession(ctx, admin, pgx.ReadWrite, func(q *db.Queries) error {
			if _, err := q.AddDepartment(ctx, "Engineering"); err != nil {
				return err
			}
			_, err := q.AddDepartment(ctx, "ENGINEERING")
			return err
		})
		wantPgError(t, err, "23505", "departments_organization_name_key")
	})

	t.Run("the audit log takes events only as the signed-in person, and only admins read it", func(t *testing.T) {
		err := store.AsSession(ctx, admin, pgx.ReadWrite, func(q *db.Queries) error {
			return q.RecordAuditEvent(ctx, db.RecordAuditEventParams{Action: "person.updated", SubjectType: "person", SubjectID: org.managerID("bo"), Details: []byte(`{"fields":["name"]}`)})
		})
		if err != nil {
			t.Fatal(err)
		}

		err = store.AsSessionTx(ctx, admin, pgx.ReadWrite, func(_ *db.Queries, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `
				INSERT INTO audit_events (organization_id, actor_type, actor_id, action, subject_type)
				VALUES ($1, 'person', $2, 'person.updated', 'person')`, org.id, org.people["bo"])
			return err
		})
		wantRowLevelSecurityRefusal(t, err)

		count := func(session []byte) int {
			var n int
			err := store.AsSessionTx(ctx, session, pgx.ReadOnly, func(_ *db.Queries, tx pgx.Tx) error {
				return tx.QueryRow(ctx, "SELECT count(*) FROM audit_events").Scan(&n)
			})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if admins, members := count(admin), count(member); admins != 1 || members != 0 {
			t.Errorf("audit events seen: admin %d, member %d; want 1 and 0", admins, members)
		}
	})

	t.Run("nobody changes or deletes audit events", func(t *testing.T) {
		for _, statement := range []string{"UPDATE audit_events SET action = 'person.created'", "DELETE FROM audit_events", "TRUNCATE audit_events"} {
			_, err := database.API.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Errorf("%s as app_api: err = %v, want permission denied", statement, err)
			}
			_, err = database.Owner.Exec(ctx, statement)
			if err == nil || !strings.Contains(err.Error(), "audit events cannot be changed or deleted") {
				t.Errorf("%s as the owner: err = %v, want the append-only refusal", statement, err)
			}
		}
	})
}

// wantRowLevelSecurityRefusal checks that a row-level security policy refused a write.
func wantRowLevelSecurityRefusal(t *testing.T, err error) {
	t.Helper()
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pgErr.Code != "42501" || !strings.Contains(pgErr.Message, "row-level security") {
		t.Fatalf("err = %v, want a row-level security refusal", err)
	}
}

func TestCommandLineQueries(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "ana")
	org.add("member", "bo")
	owner := db.New(database.Owner)

	t.Run("promote makes an active person an admin and says what they were", func(t *testing.T) {
		promoted, err := owner.PromotePerson(ctx, "BO@example.com")
		if err != nil || promoted.ID != org.people["bo"] || promoted.PreviousRole != "member" {
			t.Fatalf("PromotePerson = %+v, %v; want Bo, previously a member", promoted, err)
		}
		again, err := owner.PromotePerson(ctx, "bo@example.com")
		if err != nil || again.PreviousRole != "admin" {
			t.Fatalf("PromotePerson again = %+v, %v; want previously an admin", again, err)
		}
	})

	t.Run("promote finds nobody deactivated or unknown", func(t *testing.T) {
		org.add("member", "cy")
		if _, err := owner.DeactivatePerson(ctx, org.people["cy"]); err != nil {
			t.Fatal(err)
		}
		for _, email := range []string{"cy@example.com", "nobody@example.com"} {
			if _, err := owner.PromotePerson(ctx, email); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("PromotePerson(%s): err = %v, want no row", email, err)
			}
		}
	})

	t.Run("the commands' events name the command line as the actor", func(t *testing.T) {
		recorded, err := owner.RecordCommandLineEvent(ctx, db.RecordCommandLineEventParams{Action: "sign_in_link.created", Email: "ANA@example.com", Details: []byte("{}")})
		if err != nil || recorded != 1 {
			t.Fatalf("RecordCommandLineEvent = %d, %v; want 1", recorded, err)
		}
		var actorType, subject string
		var actorID *uuid.UUID
		err = database.Owner.QueryRow(ctx, "SELECT actor_type, actor_id, subject_id::text FROM audit_events WHERE action = 'sign_in_link.created'").Scan(&actorType, &actorID, &subject)
		if err != nil || actorType != "cli" || actorID != nil || subject != org.people["ana"].String() {
			t.Errorf("event: %s %v %s, %v; want the command line, about Ana", actorType, actorID, subject, err)
		}
		if recorded, err := owner.RecordCommandLineEvent(ctx, db.RecordCommandLineEventParams{Action: "sign_in_link.created", Email: "nobody@example.com", Details: []byte("{}")}); err != nil || recorded != 0 {
			t.Errorf("RecordCommandLineEvent for nobody = %d, %v; want 0", recorded, err)
		}
	})
}

func TestAuditRetention(t *testing.T) {
	t.Parallel()
	database := migrated(t)
	ctx := t.Context()
	org := newOrganization(t, database)
	org.add("admin", "ana")
	event := func(daysAgo int) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		err := database.Owner.QueryRow(ctx, `
			INSERT INTO audit_events (organization_id, at, actor_type, actor_id, action, subject_type)
			VALUES ($1, now() - make_interval(days => $2), 'person', $3, 'person.updated', 'person') RETURNING id`,
			org.id, daysAgo, org.people["ana"]).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	worker := db.New(database.Worker)

	old, recent := event(400), event(10)

	t.Run("an event within the retention cannot be deleted, even by the owner", func(t *testing.T) {
		_, err := database.Owner.Exec(ctx, "DELETE FROM audit_events WHERE id = $1", recent)
		if err == nil || !strings.Contains(err.Error(), "audit events cannot be changed or deleted") {
			t.Errorf("err = %v, want the append-only refusal", err)
		}
	})

	t.Run("the purge deletes what is past the retention, and records that it did", func(t *testing.T) {
		purged, err := worker.PurgeOldAuditEvents(ctx)
		if err != nil || purged != 1 {
			t.Fatalf("PurgeOldAuditEvents = %d, %v; want 1", purged, err)
		}
		var left []string
		rows, err := database.Owner.Query(ctx, "SELECT CASE WHEN id = $1 THEN 'old' WHEN id = $2 THEN 'recent' ELSE action || ' ' || actor_type || ' ' || details::text END FROM audit_events ORDER BY at", old, recent)
		if err != nil {
			t.Fatal(err)
		}
		left, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(left, ", ") != `recent, audit_log.purged system {"events": 1}` {
			t.Errorf("events left = %q", left)
		}
	})

	t.Run("a shorter retention purges more, and nothing purges an empty run", func(t *testing.T) {
		event(200)
		if purged, err := worker.PurgeOldAuditEvents(ctx); err != nil || purged != 0 {
			t.Fatalf("PurgeOldAuditEvents = %d, %v; want 0 within a year", purged, err)
		}
		if _, err := database.Owner.Exec(ctx, "UPDATE organizations SET audit_retention_days = 180"); err != nil {
			t.Fatal(err)
		}
		if purged, err := worker.PurgeOldAuditEvents(ctx); err != nil || purged != 1 {
			t.Fatalf("PurgeOldAuditEvents = %d, %v; want 1 after six months", purged, err)
		}
		_, err := database.Owner.Exec(ctx, "UPDATE organizations SET audit_retention_days = 30")
		wantPgError(t, err, "23514", "organizations_audit_retention_days_check")
	})
}

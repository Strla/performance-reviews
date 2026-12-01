package httpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
)

func TestAuditLogAPI(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()
	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	var organizationID, anaID uuid.UUID
	err := postgres.Owner.QueryRow(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role) SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization
		RETURNING organization_id, id`).Scan(&organizationID, &anaID)
	if err != nil {
		t.Fatal(err)
	}

	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	inserter, err := jobs.NewInserter()
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    database.NewStore(postgres.API),
		Auth:     db.New(postgres.Auth),
		Cookies:  auth.NewCookies(appURL),
		Jobs:     inserter,
		Frontend: builtFrontend,
	})
	owner := db.New(postgres.Owner)
	ana := newBrowser(t, server.URL)
	signInAs(t, ana, owner, "ana@example.com")

	list := func(b *browser, query string) api.AuditEventPage {
		t.Helper()
		got := b.do(http.MethodGet, "/api/audit-events"+query, nil, nil)
		wantStatus(t, "list "+query, got, http.StatusOK)
		return decode[api.AuditEventPage](t, got)
	}

	// Ana adds Bo, gives him a title, adds a department, and an admin command signs him in by link.
	got := ana.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Bo", Email: "bo@example.com", ManagerId: &anaID, Role: api.PersonChangeRoleMember}, nil)
	wantStatus(t, "add Bo", got, http.StatusCreated)
	bo := decode[api.Person](t, got)
	got = ana.do(http.MethodPut, "/api/people/"+bo.Id.String(), api.PersonChange{Name: "Bo", Email: "bo@example.com", Title: new("Secret project lead"), ManagerId: &anaID, Role: api.PersonChangeRoleMember}, nil)
	wantStatus(t, "give Bo a title", got, http.StatusOK)
	wantStatus(t, "add a department", ana.do(http.MethodPost, "/api/departments", api.DepartmentChange{Name: "Sales"}, nil), http.StatusCreated)
	if _, err := owner.RecordCommandLineEvent(ctx, db.RecordCommandLineEventParams{Action: "sign_in_link.created", Email: "bo@example.com", Details: []byte("{}")}); err != nil {
		t.Fatal(err)
	}

	page := list(ana, "")
	var actions []string
	for _, event := range page.Events {
		actions = append(actions, event.Action)
	}
	if want := "sign_in_link.created department.created person.updated person.created"; strings.Join(actions, " ") != want {
		t.Fatalf("actions = %v, want %s, newest first", actions, want)
	}
	if page.Next != nil {
		t.Errorf("next = %q on the only page", *page.Next)
	}
	link, department, updated, created := page.Events[0], page.Events[1], page.Events[2], page.Events[3]
	if link.ActorType != api.AuditEventActorTypeCli || link.ActorId != nil || link.ActorName != nil || link.SubjectName == nil || *link.SubjectName != "Bo" {
		t.Errorf("the command's event = %+v, want from the command line, about Bo", link)
	}
	if department.SubjectType != api.AuditEventSubjectTypeDepartment || department.SubjectName == nil || *department.SubjectName != "Sales" {
		t.Errorf("the department's event = %+v, want about Sales", department)
	}
	if created.ActorType != api.AuditEventActorTypePerson || created.ActorId == nil || *created.ActorId != anaID || created.ActorName == nil || *created.ActorName != "Ana" ||
		created.SubjectId == nil || *created.SubjectId != bo.Id || created.SubjectName == nil || *created.SubjectName != "Bo" {
		t.Errorf("the created event = %+v, want Ana adding Bo", created)
	}
	if created.ClientIp == nil || *created.ClientIp != "127.0.0.1" {
		t.Errorf("the created event's address = %v, want 127.0.0.1", created.ClientIp)
	}
	if fields, ok := updated.Details["fields"].([]any); !ok || len(fields) != 1 || fields[0] != "title" {
		t.Errorf("the update's details = %v, want the changed field's name", updated.Details)
	}
	if got := fmt.Sprint(updated.Details); strings.Contains(got, "Secret") {
		t.Errorf("the update's details %s hold the text Ana typed", got)
	}

	t.Run("filters", func(t *testing.T) {
		if page := list(ana, "?action=person.created"); len(page.Events) != 1 || page.Events[0].Id != created.Id {
			t.Errorf("person.created events = %+v, want only Bo's", page.Events)
		}
		// Bo did nothing, but three events are about him.
		if page := list(ana, "?person="+bo.Id.String()); len(page.Events) != 3 {
			t.Errorf("events about Bo = %d, want 3", len(page.Events))
		}
		// Ana did three, the department included.
		if page := list(ana, "?person="+anaID.String()); len(page.Events) != 3 {
			t.Errorf("events by Ana = %d, want 3", len(page.Events))
		}
	})

	t.Run("pages", func(t *testing.T) {
		// 120 more events, some at the same moment, so the ID orders them where the time ties.
		_, err := postgres.Owner.Exec(ctx, `
			INSERT INTO audit_events (organization_id, at, actor_type, action, subject_type)
			SELECT $1, now() - make_interval(secs => n / 3), 'system', 'audit_log.purged', 'organization'
			FROM generate_series(1, 120) AS n`, organizationID)
		if err != nil {
			t.Fatal(err)
		}

		seen := map[uuid.UUID]bool{}
		var last time.Time
		pages, query := 0, ""
		for {
			page := list(ana, query)
			pages++
			for _, event := range page.Events {
				if seen[event.Id] {
					t.Fatalf("event %s is on two pages", event.Id)
				}
				if !last.IsZero() && event.At.After(last) {
					t.Fatalf("event at %s comes after one at %s", event.At, last)
				}
				seen[event.Id], last = true, event.At
			}
			if page.Next == nil {
				break
			}
			if len(page.Events) != 50 {
				t.Fatalf("page %d has %d events, want 50", pages, len(page.Events))
			}
			query = "?before=" + url.QueryEscape(*page.Next)
		}
		if len(seen) != 124 || pages != 3 {
			t.Errorf("read %d events on %d pages, want 124 on 3", len(seen), pages)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, before := range []string{"yesterday", "2026-12-01T10:00:00Z", "2026-12-01T10:00:00Z_not-an-id", "_" + anaID.String()} {
			wantProblem(t, "before="+before, ana.do(http.MethodGet, "/api/audit-events?before="+url.QueryEscape(before), nil, nil), http.StatusBadRequest, "before")
		}

		member := newBrowser(t, server.URL)
		signInAs(t, member, owner, "bo@example.com")
		wantStatus(t, "a member reads the log", member.do(http.MethodGet, "/api/audit-events", nil, nil), http.StatusForbidden)
		wantStatus(t, "a member reads the status", member.do(http.MethodGet, "/api/admin/status", nil, nil), http.StatusForbidden)
	})
}

func TestStatusAPI(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()
	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Owner.Exec(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role, status, deactivated_at)
		SELECT id, email, name, role, status, CASE WHEN status = 'deactivated' THEN now() END
		FROM organization, (VALUES ('ana@example.com', 'Ana', 'admin', 'active'), ('bo@example.com', 'Bo', 'member', 'active'),
			('cy@example.com', 'Cy', 'admin', 'deactivated')) AS p (email, name, role, status)`)
	if err != nil {
		t.Fatal(err)
	}
	// Two jobs wait, and one failed for good; its arguments hold an address, which the status must not show.
	_, err = postgres.Owner.Exec(ctx, `
		INSERT INTO river_job (kind, args, state, attempt, max_attempts, scheduled_at, finalized_at, errors, queue)
		VALUES ('send_sign_in_code', '{}', 'available', 0, 5, now() - interval '90 seconds', NULL, NULL, 'email'),
			('send_sign_in_code', '{}', 'available', 0, 5, now(), NULL, NULL, 'email'),
			('send_email_changed', '{"to": "secret@example.com"}', 'discarded', 5, 5, now(), now(),
				ARRAY[jsonb_build_object('at', now(), 'attempt', 5, 'error', 'dial tcp: connection refused ' || repeat('x', 400))], 'email')`)
	if err != nil {
		t.Fatal(err)
	}
	_, appVersion, err := database.SchemaVersions(ctx, postgres.API)
	if err != nil {
		t.Fatal(err)
	}

	appURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	startedAt := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	server := newTestServerWithConfig(t, Config{
		AppURL:   appURL,
		Database: postgres.API,
		Store:    database.NewStore(postgres.API),
		Auth:     db.New(postgres.Auth),
		Cookies:  auth.NewCookies(appURL),
		Frontend: builtFrontend,
		About: api.About{
			Version:       "v0.1.0",
			StartedAt:     startedAt,
			SchemaVersion: appVersion,
			Email:         &api.EmailAbout{Host: "smtp.example.com", Port: 587, From: "reviews@example.com"},
		},
	})
	ana := newBrowser(t, server.URL)
	signInAs(t, ana, db.New(postgres.Owner), "ana@example.com")

	got := ana.do(http.MethodGet, "/api/admin/status", nil, nil)
	wantStatus(t, "read the status", got, http.StatusOK)
	if strings.Contains(got.body, "secret@example.com") {
		t.Errorf("the status shows a job's arguments: %s", got.body)
	}
	status := decode[api.Status](t, got)

	if status.Version != "v0.1.0" || !status.StartedAt.Equal(startedAt) || status.AuditRetentionDays != 365 {
		t.Errorf("version %q, started %s, retention %d", status.Version, status.StartedAt, status.AuditRetentionDays)
	}
	if !strings.HasPrefix(status.Database.ServerVersion, "19") || status.Database.SchemaVersion != appVersion || status.Database.ExpectedSchemaVersion != appVersion {
		t.Errorf("database = %+v, want PostgreSQL 19 at schema %d", status.Database, appVersion)
	}
	if !status.Email.Configured || status.Email.Host == nil || *status.Email.Host != "smtp.example.com" || status.Email.Port == nil || *status.Email.Port != 587 {
		t.Errorf("email = %+v", status.Email)
	}
	if status.SingleSignOn.Configured || status.SingleSignOn.Name != nil {
		t.Errorf("single sign-on = %+v, want not configured", status.SingleSignOn)
	}
	if status.People.Active != 2 || status.People.Deactivated != 1 || status.People.Admins != 1 {
		t.Errorf("people = %+v, want 2 active, 1 deactivated and 1 active admin", status.People)
	}

	jobs := status.Jobs
	if jobs.Available != 2 || jobs.Discarded != 1 || jobs.Running != 0 || jobs.Retryable != 0 {
		t.Errorf("jobs = %+v, want 2 available and 1 discarded", jobs)
	}
	if jobs.OldestWaitingSeconds == nil || *jobs.OldestWaitingSeconds < 90 || *jobs.OldestWaitingSeconds > 150 {
		t.Errorf("the oldest job waited %v seconds, want about 90", jobs.OldestWaitingSeconds)
	}
	if len(jobs.RecentFailures) != 1 {
		t.Fatalf("recent failures = %+v, want the discarded job", jobs.RecentFailures)
	}
	failure := jobs.RecentFailures[0]
	if failure.Kind != "send_email_changed" || failure.Attempt != 5 || failure.MaxAttempts != 5 || failure.Discarded == nil || !*failure.Discarded ||
		!strings.HasPrefix(failure.Error, "dial tcp: connection refused") || len([]rune(failure.Error)) != 300 || !strings.HasSuffix(failure.Error, "…") {
		t.Errorf("failure = %+v, want the last error shortened to 300 characters", failure)
	}
}

package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
	"github.com/strla/performance-reviews/internal/jobs"
	"github.com/strla/performance-reviews/internal/mail"
)

// decode reads a JSON response body into a value of type T.
func decode[T any](t *testing.T, got result) T {
	t.Helper()
	var value T
	if err := json.Unmarshal([]byte(got.body), &value); err != nil {
		t.Fatalf("decode %s: %v", got.body, err)
	}
	return value
}

// wantConflict checks a 409 problem with the given code.
func wantConflict(t *testing.T, step string, got result, code api.ProblemCode) {
	t.Helper()
	wantStatus(t, step, got, http.StatusConflict)
	if problem := decode[api.Problem](t, got); problem.Code == nil || *problem.Code != code {
		t.Fatalf("%s: problem = %s, want code %s", step, got.body, code)
	}
}

func TestPeopleAPI(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()
	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	var anaID uuid.UUID
	err := postgres.Owner.QueryRow(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role) SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization
		RETURNING id`).Scan(&anaID)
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
	add := func(change api.PersonChange) api.Person {
		t.Helper()
		got := ana.do(http.MethodPost, "/api/people", change, nil)
		wantStatus(t, "add "+change.Name, got, http.StatusCreated)
		return decode[api.Person](t, got)
	}
	update := func(b *browser, person api.Person, edit func(*api.PersonChange)) result {
		change := api.PersonChange{Name: person.Name, Email: person.Email, Title: person.Title, DepartmentId: person.DepartmentId, ManagerId: person.ManagerId, Role: api.PersonChangeRole(person.Role)}
		edit(&change)
		return b.do(http.MethodPut, "/api/people/"+person.Id.String(), change, nil)
	}
	get := func(b *browser, id uuid.UUID) api.Person {
		t.Helper()
		got := b.do(http.MethodGet, "/api/people/"+id.String(), nil, nil)
		wantStatus(t, "get a person", got, http.StatusOK)
		return decode[api.Person](t, got)
	}

	// Ana adds Bo, with an address in the ASCII form Chromium sends, spaces around his name and a title.
	bo := add(api.PersonChange{Name: " Bo ", Email: "Bo@xn--bcher-kva.de", Title: new(" Engineer "), ManagerId: &anaID, Role: api.PersonChangeRoleMember})
	if bo.Name != "Bo" || bo.Email != "Bo@bücher.de" || bo.Title == nil || *bo.Title != "Engineer" || bo.ManagerId == nil || *bo.ManagerId != anaID || bo.Status != api.PersonStatusActive {
		t.Errorf("added %+v", bo)
	}
	wantConflict(t, "the same address in other capitals", ana.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Bob", Email: "BO@bücher.de", Role: api.PersonChangeRoleMember}, nil), api.ProblemCodeEmailTaken)
	wantProblem(t, "a name with a line break", ana.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Cy\nX", Email: "cy@example.com", Role: api.PersonChangeRoleMember}, nil), http.StatusBadRequest, "cannot be used")
	wantProblem(t, "an unknown role", ana.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Cy", Email: "cy@example.com", Role: "owner"}, nil), http.StatusBadRequest, "admin or member")
	wantProblem(t, "a manager who does not exist", ana.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Cy", Email: "cy@example.com", ManagerId: new(uuid.New()), Role: api.PersonChangeRoleMember}, nil), http.StatusBadRequest, "does not exist")

	cy := add(api.PersonChange{Name: "Cy", Email: "cy@example.com", ManagerId: &bo.Id, Role: api.PersonChangeRoleMember})

	t.Run("members see the people and change nothing", func(t *testing.T) {
		member := newBrowser(t, server.URL)
		signInAs(t, member, owner, "cy@example.com")

		people := decode[[]api.Person](t, member.do(http.MethodGet, "/api/people", nil, nil))
		if len(people) != 3 {
			t.Errorf("a member sees %d people, want 3", len(people))
		}
		wantProblem(t, "a member adds someone", member.do(http.MethodPost, "/api/people", api.PersonChange{Name: "Di", Email: "di@example.com", Role: api.PersonChangeRoleMember}, nil), http.StatusForbidden, "Only admins")
		wantProblem(t, "a member makes themself an admin", update(member, cy, func(c *api.PersonChange) { c.Role = api.PersonChangeRoleAdmin }), http.StatusForbidden, "Only admins")
		wantProblem(t, "a member deactivates someone", member.do(http.MethodPost, "/api/people/"+bo.Id.String()+"/deactivate", nil, nil), http.StatusForbidden, "Only admins")
		wantProblem(t, "a member adds a department", member.do(http.MethodPost, "/api/departments", api.DepartmentChange{Name: "Sales"}, nil), http.StatusForbidden, "Only admins")
	})

	t.Run("departments", func(t *testing.T) {
		got := ana.do(http.MethodPost, "/api/departments", api.DepartmentChange{Name: " Engineering "}, nil)
		wantStatus(t, "add a department", got, http.StatusCreated)
		engineering := decode[api.Department](t, got)
		wantConflict(t, "the same name in capitals", ana.do(http.MethodPost, "/api/departments", api.DepartmentChange{Name: "ENGINEERING"}, nil), api.ProblemCodeDepartmentTaken)

		wantStatus(t, "put Bo in it, as a staff engineer", update(ana, bo, func(c *api.PersonChange) {
			c.DepartmentId, c.Title = &engineering.Id, new("Staff engineer")
		}), http.StatusOK)
		departments := decode[[]api.Department](t, ana.do(http.MethodGet, "/api/departments", nil, nil))
		if len(departments) != 1 || departments[0].Name != "Engineering" || departments[0].PeopleCount != 1 {
			t.Errorf("departments = %+v, want Engineering with 1 person", departments)
		}

		got = ana.do(http.MethodPut, "/api/departments/"+engineering.Id.String(), api.DepartmentChange{Name: "Product engineering"}, nil)
		wantStatus(t, "rename it", got, http.StatusOK)
		if renamed := decode[api.Department](t, got); renamed.Name != "Product engineering" || renamed.PeopleCount != 1 {
			t.Errorf("renamed = %+v", renamed)
		}

		wantStatus(t, "delete it", ana.do(http.MethodDelete, "/api/departments/"+engineering.Id.String(), nil, nil), http.StatusNoContent)
		if bo = get(ana, bo.Id); bo.DepartmentId != nil {
			t.Errorf("Bo keeps the deleted department %v", bo.DepartmentId)
		}
		wantProblem(t, "delete it again", ana.do(http.MethodDelete, "/api/departments/"+engineering.Id.String(), nil, nil), http.StatusNotFound, "no such department")
	})

	t.Run("nobody reports to one of their own reports", func(t *testing.T) {
		wantConflict(t, "Bo under Cy, who reports to Bo", update(ana, bo, func(c *api.PersonChange) { c.ManagerId = &cy.Id }), api.ProblemCodeManagerCycle)
		wantConflict(t, "Bo under himself", update(ana, bo, func(c *api.PersonChange) { c.ManagerId = &bo.Id }), api.ProblemCodeManagerCycle)
	})

	t.Run("a changed address is told to the old one, and a new admin hears of it", func(t *testing.T) {
		got := update(ana, bo, func(c *api.PersonChange) { c.Email = "bo@example.com" })
		wantStatus(t, "change Bo's address", got, http.StatusOK)
		bo = decode[api.Person](t, got)
		if message := nextMail(); message.To != "Bo@bücher.de" || message.Subject != "The email address of your account was changed" {
			t.Errorf("notice = %+v, want it at the old address", message)
		}

		got = update(ana, cy, func(c *api.PersonChange) { c.Role = api.PersonChangeRoleAdmin })
		wantStatus(t, "make Cy an admin", got, http.StatusOK)
		cy = decode[api.Person](t, got)
		if message := nextMail(); message.To != "cy@example.com" || message.Subject != "You are now an admin" {
			t.Errorf("notice = %+v, want Cy told", message)
		}
	})

	t.Run("deactivating moves the reports up, ends the sessions, and only admins see who left", func(t *testing.T) {
		boBrowser := newBrowser(t, server.URL)
		signInAs(t, boBrowser, owner, "bo@example.com")

		got := ana.do(http.MethodPost, "/api/people/"+bo.Id.String()+"/deactivate", nil, nil)
		wantStatus(t, "deactivate Bo", got, http.StatusOK)
		if deactivated := decode[api.Person](t, got); deactivated.Status != api.PersonStatusDeactivated || deactivated.DeactivatedAt == nil {
			t.Errorf("deactivated = %+v", deactivated)
		}
		if cy = get(ana, cy.Id); cy.ManagerId == nil || *cy.ManagerId != anaID {
			t.Errorf("Cy reports to %v, want Ana, Bo's manager", cy.ManagerId)
		}
		wantStatus(t, "Bo's session", boBrowser.do(http.MethodGet, "/api/me", nil, nil), http.StatusUnauthorized)
		wantConflict(t, "deactivate Bo again", ana.do(http.MethodPost, "/api/people/"+bo.Id.String()+"/deactivate", nil, nil), api.ProblemCodeStatusUnchanged)

		if people := decode[[]api.Person](t, ana.do(http.MethodGet, "/api/people", nil, nil)); len(people) != 3 {
			t.Errorf("an admin sees %d people, want 3, Bo among them", len(people))
		}
		wantStatus(t, "make Cy a member again", update(ana, cy, func(c *api.PersonChange) { c.Role = api.PersonChangeRoleMember }), http.StatusOK)
		member := newBrowser(t, server.URL)
		signInAs(t, member, owner, "cy@example.com")
		if people := decode[[]api.Person](t, member.do(http.MethodGet, "/api/people", nil, nil)); len(people) != 2 {
			t.Errorf("a member sees %d people, want 2, without Bo", len(people))
		}
		wantProblem(t, "a member opens Bo", member.do(http.MethodGet, "/api/people/"+bo.Id.String(), nil, nil), http.StatusNotFound, "no such person")

		got = ana.do(http.MethodPost, "/api/people/"+bo.Id.String()+"/reactivate", nil, nil)
		wantStatus(t, "reactivate Bo", got, http.StatusOK)
		if bo = decode[api.Person](t, got); bo.Status != api.PersonStatusActive || bo.Role != api.PersonRoleMember {
			t.Errorf("reactivated = %+v", bo)
		}
		wantConflict(t, "reactivate Bo again", ana.do(http.MethodPost, "/api/people/"+bo.Id.String()+"/reactivate", nil, nil), api.ProblemCodeStatusUnchanged)
	})

	t.Run("a report can take over their manager's team", func(t *testing.T) {
		dee := add(api.PersonChange{Name: "Dee", Email: "dee@example.com", ManagerId: &anaID, Role: api.PersonChangeRoleMember})
		eve := add(api.PersonChange{Name: "Eve", Email: "eve@example.com", ManagerId: &dee.Id, Role: api.PersonChangeRoleMember})
		fay := add(api.PersonChange{Name: "Fay", Email: "fay@example.com", ManagerId: &dee.Id, Role: api.PersonChangeRoleMember})

		got := ana.do(http.MethodPost, "/api/people/"+dee.Id.String()+"/deactivate", api.Deactivation{ReportsMoveTo: &eve.Id}, nil)
		wantStatus(t, "deactivate Dee, Eve taking over", got, http.StatusOK)
		if eve = get(ana, eve.Id); eve.ManagerId == nil || *eve.ManagerId != anaID {
			t.Errorf("Eve reports to %v, want Ana", eve.ManagerId)
		}
		if fay = get(ana, fay.Id); fay.ManagerId == nil || *fay.ManagerId != eve.Id {
			t.Errorf("Fay reports to %v, want Eve", fay.ManagerId)
		}
		wantConflict(t, "move reports to a deactivated manager", ana.do(http.MethodPost, "/api/people/"+eve.Id.String()+"/deactivate", api.Deactivation{ReportsMoveTo: &dee.Id}, nil), api.ProblemCodeManagerInactive)
	})

	t.Run("an organization keeps an active admin, and nobody deactivates themself", func(t *testing.T) {
		wantConflict(t, "Ana deactivates herself", ana.do(http.MethodPost, "/api/people/"+anaID.String()+"/deactivate", nil, nil), api.ProblemCodeOwnAccount)
		anaPerson := get(ana, anaID)
		wantConflict(t, "Ana, the only admin, makes herself a member", update(ana, anaPerson, func(c *api.PersonChange) { c.Role = api.PersonChangeRoleMember }), api.ProblemCodeLastAdmin)
	})

	t.Run("the audit log has what Ana did, without the text she typed", func(t *testing.T) {
		rows, err := postgres.Owner.Query(ctx, `
			SELECT actor_type, coalesce(actor_id = $1, false), action, details::text, host(client_ip)
			FROM audit_events ORDER BY at, id`, anaID)
		if err != nil {
			t.Fatal(err)
		}
		type event struct {
			actorType string
			byAna     bool
			action    string
			details   string
			ip        string
		}
		events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (event, error) {
			var e event
			err := row.Scan(&e.actorType, &e.byAna, &e.action, &e.details, &e.ip)
			return e, err
		})
		if err != nil {
			t.Fatal(err)
		}

		var actions []string
		for _, e := range events {
			actions = append(actions, e.action)
			if e.actorType != "person" || !e.byAna || e.ip != "127.0.0.1" {
				t.Errorf("event %+v, want Ana from 127.0.0.1", e)
			}
			if strings.Contains(e.details, "@") || strings.Contains(e.details, "ngineer\"") {
				t.Errorf("event %s keeps typed text: %s", e.action, e.details)
			}
		}
		want := []string{
			"person.created", "person.created",
			"department.created", "person.updated", "department.renamed", "department.deleted",
			"person.updated", "person.role_changed",
			"person.deactivated", "person.role_changed", "person.reactivated",
			"person.created", "person.created", "person.created", "person.deactivated",
		}
		if strings.Join(actions, " ") != strings.Join(want, " ") {
			t.Errorf("actions =\n%q\nwant\n%q", actions, want)
		}
	})
}

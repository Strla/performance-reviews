package httpserver

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/strla/performance-reviews/internal/api"
	"github.com/strla/performance-reviews/internal/auth"
	"github.com/strla/performance-reviews/internal/database"
	"github.com/strla/performance-reviews/internal/database/databasetest"
	"github.com/strla/performance-reviews/internal/database/db"
)

// thirtyPeopleCSV is a company of 30 in three levels, saved as Excel in Croatia saves "CSV UTF-8": a byte-order
// mark, semicolons and CRLF. Reports come before their managers.
func thirtyPeopleCSV() string {
	var b strings.Builder
	b.WriteString("\ufeffEmail;Name;Job title;Department;Manager email;Role\r\n")
	for i := 29; i >= 0; i-- {
		manager := ""
		switch {
		case i >= 10:
			manager = fmt.Sprintf("p%02d@example.com", i%3+1)
		case i >= 1:
			manager = "p00@example.com"
		}
		fmt.Fprintf(&b, "p%02d@example.com;Osoba %02d Šarić;Inženjer;Engineering;%s;member\r\n", i, i, manager)
	}
	return b.String()
}

func TestPeopleImport(t *testing.T) {
	t.Parallel()
	postgres := databasetest.Start(t)
	ctx := t.Context()
	if _, err := database.Migrate(ctx, postgres.Owner); err != nil {
		t.Fatal(err)
	}
	_, err := postgres.Owner.Exec(ctx, `
		WITH organization AS (INSERT INTO organizations (name) VALUES ('Example') RETURNING id)
		INSERT INTO people (organization_id, email, name, role)
		SELECT id, 'ana@example.com', 'Ana', 'admin' FROM organization
		UNION ALL SELECT id, 'bo@example.com', 'Bo', 'member' FROM organization`)
	if err != nil {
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
	owner := db.New(postgres.Owner)
	ana := newBrowser(t, server.URL)
	signInAs(t, ana, owner, "ana@example.com")
	preview := func(csv string) api.PeopleImportPreview {
		t.Helper()
		got := ana.do(http.MethodPost, "/api/people/import/preview", api.PeopleImportFile{Csv: csv}, nil)
		wantStatus(t, "preview", got, http.StatusOK)
		return decode[api.PeopleImportPreview](t, got)
	}
	apply := func(csv, hash string) result {
		return ana.do(http.MethodPost, "/api/people/import", api.PeopleImportFile{Csv: csv, PlanHash: &hash}, nil)
	}

	csv := thirtyPeopleCSV()
	first := preview(csv)
	if first.Delimiter != ";" || first.Summary != (api.PeopleImportSummary{Create: 30, Warnings: 1}) || len(first.Problems) > 0 || first.NewDepartments[0] != "Engineering" {
		t.Fatalf("preview: delimiter %q, summary %+v, problems %+v, new departments %v", first.Delimiter, first.Summary, first.Problems, first.NewDepartments)
	}

	t.Run("a CSV of 30 people with managers imports", func(t *testing.T) {
		got := apply(csv, first.PlanHash)
		wantStatus(t, "import", got, http.StatusOK)
		if imported := decode[api.PeopleImportResult](t, got); imported != (api.PeopleImportResult{Created: 30}) {
			t.Errorf("result = %+v", imported)
		}

		var people, paths, mismatches int
		err := postgres.Owner.QueryRow(ctx, `
			WITH RECURSIVE truth (ancestor_id, descendant_id, depth) AS (
				SELECT manager_id, id, 1 FROM people WHERE manager_id IS NOT NULL
				UNION ALL
				SELECT p.manager_id, t.descendant_id, t.depth + 1 FROM truth AS t JOIN people AS p ON p.id = t.ancestor_id WHERE p.manager_id IS NOT NULL
			)
			SELECT (SELECT count(*) FROM people WHERE email LIKE 'p__@example.com'),
			       (SELECT count(*) FROM reporting_paths),
			       (SELECT count(*) FROM ((SELECT * FROM truth EXCEPT SELECT ancestor_id, descendant_id, depth FROM reporting_paths)
			                              UNION ALL (SELECT ancestor_id, descendant_id, depth FROM reporting_paths EXCEPT SELECT * FROM truth)) AS d)`).
			Scan(&people, &paths, &mismatches)
		if err != nil {
			t.Fatal(err)
		}
		// p00 leads p01 to p09; p01 to p03 each lead seven of p10 to p29, two levels below p00.
		if people != 30 || paths != 49 || mismatches != 0 {
			t.Errorf("%d people, %d paths, %d mismatches; want 30, 49 and 0", people, paths, mismatches)
		}

		var name, title, department, manager string
		err = postgres.Owner.QueryRow(ctx, `
			SELECT p.name, p.title, d.name, m.email FROM people AS p
			JOIN departments AS d ON d.id = p.department_id JOIN people AS m ON m.id = p.manager_id
			WHERE p.email = 'p29@example.com'`).Scan(&name, &title, &department, &manager)
		if err != nil || name != "Osoba 29 Šarić" || title != "Inženjer" || department != "Engineering" || manager != "p03@example.com" {
			t.Errorf("p29: %s, %s, %s, %s, %v", name, title, department, manager, err)
		}
	})

	t.Run("importing the same file again changes nothing", func(t *testing.T) {
		again := preview(csv)
		if again.Summary != (api.PeopleImportSummary{Unchanged: 30}) {
			t.Fatalf("summary = %+v", again.Summary)
		}
		wantStatus(t, "import again", apply(csv, again.PlanHash), http.StatusOK)
	})

	t.Run("a preview that no longer holds is refused, and changes nothing", func(t *testing.T) {
		changed := strings.Replace(csv, "Osoba 05 Šarić", "Osoba Pet", 1)
		stale := preview(changed)
		if stale.Summary.Update != 1 {
			t.Fatalf("summary = %+v", stale.Summary)
		}
		// Someone renames p05 to the file's name meanwhile, so the file would change nothing.
		if _, err := postgres.Owner.Exec(ctx, "UPDATE people SET name = 'Osoba Pet' WHERE email = 'p05@example.com'"); err != nil {
			t.Fatal(err)
		}
		wantConflict(t, "apply the stale preview", apply(changed, stale.PlanHash), api.ProblemCodePlanChanged)
		wantProblem(t, "apply without a preview", ana.do(http.MethodPost, "/api/people/import", api.PeopleImportFile{Csv: changed}, nil), http.StatusBadRequest, "planHash")
	})

	t.Run("a file with problems previews them and cannot be imported", func(t *testing.T) {
		bad := preview("email;name;manager_email\nx@example.com;X;y@example.com\ny@example.com;Y;x@example.com\nz@example.com;Z;nobody@example.com\n")
		codes := map[int]api.PeopleImportIssueCode{}
		for _, row := range bad.Rows {
			if row.Action != api.PeopleImportRowActionError || len(row.Problems) != 1 {
				t.Fatalf("row = %+v", row)
			}
			codes[row.Line] = row.Problems[0].Code
		}
		want := map[int]api.PeopleImportIssueCode{2: "manager-loop", 3: "manager-loop", 4: "manager-unknown"}
		if fmt.Sprint(codes) != fmt.Sprint(want) {
			t.Errorf("codes = %v, want %v", codes, want)
		}
		wantConflict(t, "import a file with problems", apply("email;name\nx@example.com;\n", bad.PlanHash), api.ProblemCodePlanChanged)

		latin2 := preview("email,name\nivan@example.com,Ivan Star\ufffdevi\ufffd\n")
		if len(latin2.Problems) != 1 || latin2.Problems[0].Code != "not-utf8" || *latin2.Problems[0].Count != 2 {
			t.Errorf("problems = %+v, want not-utf8 on line 2", latin2.Problems)
		}
	})

	t.Run("the template and the export are CSV files Excel opens, and the export imports back unchanged", func(t *testing.T) {
		template := ana.do(http.MethodGet, "/api/people/import/template?delimiter=semicolon", nil, nil)
		wantStatus(t, "template", template, http.StatusOK)
		if template.body != "\ufeffemail;name;job_title;department;manager_email;role\r\n" || template.header.Get("Content-Type") != "text/csv" ||
			template.header.Get("Content-Disposition") != `attachment; filename="people-template.csv"` {
			t.Errorf("template = %q, %v", template.body, template.header)
		}

		export := ana.do(http.MethodGet, "/api/people/export", nil, nil)
		wantStatus(t, "export", export, http.StatusOK)
		if lines := strings.Split(strings.TrimSpace(export.body), "\r\n"); len(lines) != 33 || !strings.HasPrefix(lines[0], "\ufeffemail,name,") {
			t.Fatalf("export has %d lines, starting %q", len(lines), lines[0])
		}
		if back := preview(export.body); back.Summary != (api.PeopleImportSummary{Unchanged: 32}) {
			t.Errorf("the export previews as %+v, want 32 unchanged", back.Summary)
		}
	})

	t.Run("members can do none of it", func(t *testing.T) {
		member := newBrowser(t, server.URL)
		signInAs(t, member, owner, "bo@example.com")
		wantProblem(t, "preview", member.do(http.MethodPost, "/api/people/import/preview", api.PeopleImportFile{Csv: csv}, nil), http.StatusForbidden, "Only admins")
		wantProblem(t, "import", member.do(http.MethodPost, "/api/people/import", api.PeopleImportFile{Csv: csv, PlanHash: &first.PlanHash}, nil), http.StatusForbidden, "Only admins")
		wantProblem(t, "export", member.do(http.MethodGet, "/api/people/export", nil, nil), http.StatusForbidden, "Only admins")
	})

	t.Run("the audit log records the import and the export", func(t *testing.T) {
		var imports, exports, created int
		err := postgres.Owner.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE action = 'people_import.applied'),
			       count(*) FILTER (WHERE action = 'people.exported'),
			       count(*) FILTER (WHERE action = 'person.created' AND details->>'source' = 'import')
			FROM audit_events`).Scan(&imports, &exports, &created)
		if err != nil || imports != 2 || exports != 1 || created != 30 {
			t.Errorf("imports %d, exports %d, people created %d, %v; want 2, 1 and 30", imports, exports, created, err)
		}
	})
}

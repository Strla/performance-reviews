package peopleimport

import (
	"slices"
	"testing"
	"uuid"
)

// An organization with Ana, the admin, and Bo, an engineer in Engineering who reports to her; Fay left.
type fixture struct {
	org                Organization
	ana, bo, fay       Person
	engineering        Department
	anaID, boID, fayID uuid.UUID
	engineeringID      uuid.UUID
}

func newFixture() fixture {
	f := fixture{anaID: uuid.New(), boID: uuid.New(), fayID: uuid.New(), engineeringID: uuid.New()}
	f.engineering = Department{ID: f.engineeringID, Name: "Engineering"}
	f.ana = Person{ID: f.anaID, Email: "ana@example.com", Name: "Ana Kovač", Role: "admin", Status: "active"}
	f.bo = Person{ID: f.boID, Email: "bo@example.com", Name: "Bo Horvat", Title: new("Engineer"), DepartmentID: &f.engineeringID, ManagerID: &f.anaID, Role: "member", Status: "active"}
	f.fay = Person{ID: f.fayID, Email: "fay@example.com", Name: "Fay Ilić", Role: "member", Status: "deactivated"}
	f.org = Organization{People: []Person{f.ana, f.bo, f.fay}, Departments: []Department{f.engineering}}
	return f
}

func (f fixture) plan(t *testing.T, csv string) Plan {
	t.Helper()
	file := Parse(csv)
	if len(file.Problems) > 0 {
		t.Fatalf("parse: %+v", file.Problems)
	}
	return MakePlan(file, f.org, f.anaID)
}

func codes(issues []Issue) []Code {
	var list []Code
	for _, issue := range issues {
		list = append(list, issue.Code)
	}
	return list
}

func TestPlanThirtyPeopleWithManagers(t *testing.T) {
	t.Parallel()
	f := fixture{anaID: uuid.New()}
	f.org = Organization{People: []Person{{ID: f.anaID, Email: "boss@example.com", Name: "Boss", Role: "admin", Status: "active"}}}

	plan := MakePlan(Parse(join(thirtyPeople(), ",", "\n")), f.org, f.anaID)

	if !plan.Applicable() || plan.Summary != (Summary{Create: 30, Warnings: 1}) {
		t.Fatalf("summary = %+v, problems %+v, errors %v", plan.Summary, plan.Problems, rowsInError(plan))
	}
	if !slices.Equal(plan.NewDepartments, []string{"Engineering"}) {
		t.Errorf("new departments = %v, want Engineering once", plan.NewDepartments)
	}
	// p29 is listed first and reports to p03, listed later.
	if first := plan.Rows[0]; first.Email != "p29@example.com" || first.Manager != "p03@example.com" {
		t.Errorf("first row = %+v", first)
	}
}

func rowsInError(plan Plan) map[int][]Code {
	errors := map[int][]Code{}
	for _, row := range plan.Rows {
		if len(row.Problems) > 0 {
			errors[row.Line] = codes(row.Problems)
		}
	}
	return errors
}

func TestPlanUpdatesOnlyWhatTheFileHas(t *testing.T) {
	t.Parallel()
	f := newFixture()

	t.Run("a column the file leaves out stays, and an unchanged row changes nothing", func(t *testing.T) {
		plan := f.plan(t, "email,name\nBO@example.com,Bo Horvat\n")
		if row := plan.Rows[0]; row.Action != ActionUnchanged || *row.PersonID != f.boID || deref(row.Title) != "Engineer" || row.Department != "Engineering" || row.Manager != "ana@example.com" || row.FinalRole != "member" {
			t.Errorf("row = %+v", row)
		}
	})

	t.Run("an empty cell in a column the file has clears the field", func(t *testing.T) {
		plan := f.plan(t, "email,name,job_title,department,manager_email\nbo@example.com,Bo Horvat,,,\n")
		row := plan.Rows[0]
		if row.Action != ActionUpdate || row.Title != nil || row.Department != "" || row.Manager != "" {
			t.Errorf("row = %+v", row)
		}
		want := []Change{{FieldTitle, "Engineer", ""}, {FieldDepartment, "Engineering", ""}, {FieldManagerEmail, "Ana Kovač", ""}}
		if !slices.Equal(row.Changes, want) {
			t.Errorf("changes = %+v, want %+v", row.Changes, want)
		}
	})

	t.Run("an empty role keeps the role", func(t *testing.T) {
		plan := f.plan(t, "email,name,role\nana@example.com,Ana Kovač,\nnew@example.com,New Person,\n")
		if plan.Rows[0].FinalRole != "admin" || plan.Rows[1].FinalRole != "member" || !plan.Applicable() {
			t.Errorf("rows = %+v, problems %+v", plan.Rows, plan.Problems)
		}
	})

	t.Run("departments match whatever the letter case, and a new one is created once", func(t *testing.T) {
		plan := f.plan(t, "email,name,department\nbo@example.com,Bo Horvat,ENGINEERING\nx@example.com,X,Sales\ny@example.com,Y,sales\n")
		if plan.Rows[0].Department != "Engineering" || plan.Rows[0].Action != ActionUnchanged {
			t.Errorf("Bo = %+v", plan.Rows[0])
		}
		if !slices.Equal(plan.NewDepartments, []string{"Sales"}) || plan.Rows[2].Department != "Sales" || len(plan.Rows[2].Warnings) != 0 {
			t.Errorf("new departments = %v, rows %+v", plan.NewDepartments, plan.Rows[1:])
		}
	})

	t.Run("a deactivated person is updated but not reactivated", func(t *testing.T) {
		plan := f.plan(t, "email,name\nfay@example.com,Fay Ilić-Babić\n")
		if row := plan.Rows[0]; row.Action != ActionUpdate || !slices.Equal(codes(row.Warnings), []Code{CodeNotReactivated}) {
			t.Errorf("row = %+v", row)
		}
	})

	t.Run("a new person named like someone else gets a warning", func(t *testing.T) {
		plan := f.plan(t, "email,name\nbo.horvat@example.com,Bo Horvat\n")
		if row := plan.Rows[0]; row.Action != ActionCreate || len(row.Warnings) != 1 || row.Warnings[0].Code != CodeNameOfSomeoneElse || row.Warnings[0].Value != "bo@example.com" {
			t.Errorf("row = %+v", row)
		}
	})
}

func TestPlanRefusesRows(t *testing.T) {
	t.Parallel()
	f := newFixture()

	tests := []struct {
		name string
		csv  string
		want map[int][]Code
	}{
		{"the same address twice, in other capitals", "email,name\nx@example.com,X\nX@Example.com,X\n", map[int][]Code{2: {CodeEmailDuplicate}, 3: {CodeEmailDuplicate}}},
		{"the Turkish dotted İ is another address", "email,name\nadmin@example.com,A\nadmİn@example.com,B\n", map[int][]Code{}},
		{"a manager nowhere", "email,name,manager_email\nx@example.com,X,nobody@example.com\n", map[int][]Code{2: {CodeManagerUnknown}}},
		{"their own manager", "email,name,manager_email\nx@example.com,X,x@example.com\n", map[int][]Code{2: {CodeManagerSelf}}},
		{"a deactivated manager", "email,name,manager_email\nx@example.com,X,fay@example.com\n", map[int][]Code{2: {CodeManagerInactive}}},
		{"two people managing each other", "email,name,manager_email\nx@example.com,X,y@example.com\ny@example.com,Y,x@example.com\n", map[int][]Code{2: {CodeManagerLoop}, 3: {CodeManagerLoop}}},
		{"a loop through someone not in the file", "email,name,manager_email\nana@example.com,Ana Kovač,bo@example.com\n", map[int][]Code{2: {CodeManagerLoop}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			plan := f.plan(t, test.csv)
			got := rowsInError(plan)
			if len(got) != len(test.want) {
				t.Fatalf("errors = %v, want %v", got, test.want)
			}
			for line, want := range test.want {
				if !slices.Equal(got[line], want) {
					t.Errorf("line %d: %v, want %v", line, got[line], want)
				}
			}
			if plan.Applicable() != (len(test.want) == 0) {
				t.Errorf("applicable = %t with errors %v", plan.Applicable(), got)
			}
		})
	}

	t.Run("a loop names everyone in it", func(t *testing.T) {
		plan := f.plan(t, "email,name,manager_email\nana@example.com,Ana Kovač,bo@example.com\n")
		if got := plan.Rows[0].Problems[0].Value; got != "Ana Kovač → Bo Horvat → Ana Kovač" {
			t.Errorf("loop = %q", got)
		}
	})

	t.Run("duplicates name the other lines", func(t *testing.T) {
		plan := f.plan(t, "email,name\nx@example.com,X\ny@example.com,Y\nX@example.com,X\n")
		if lines := plan.Rows[0].Problems[0].Lines; !slices.Equal(lines, []int{4}) {
			t.Errorf("lines = %v, want [4]", lines)
		}
	})
}

func TestPlanKeepsAnAdmin(t *testing.T) {
	t.Parallel()
	f := newFixture()

	plan := f.plan(t, "email,name,role\nana@example.com,Ana Kovač,member\n")
	if got := codes(plan.Problems); !slices.Contains(got, CodeOwnAdminRole) || !slices.Contains(got, CodeLastAdmin) || plan.Applicable() {
		t.Errorf("problems = %v, want her own role and the last admin", got)
	}

	plan = f.plan(t, "email,name,role\nbo@example.com,Bo Horvat,admin\n")
	if !plan.Applicable() || plan.Rows[0].Changes[0] != (Change{FieldRole, "member", "admin"}) {
		t.Errorf("making Bo an admin: %+v", plan)
	}
}

func TestPlanHash(t *testing.T) {
	t.Parallel()
	f := newFixture()
	csv := "email,name,job_title\nbo@example.com,Bo Horvat,Staff engineer\n"

	first, again := f.plan(t, csv), f.plan(t, csv)
	if first.Hash == "" || first.Hash != again.Hash {
		t.Fatalf("hashes %q and %q, want equal", first.Hash, again.Hash)
	}

	// Someone changed Bo's title to the file's meanwhile: the same file now changes nothing.
	f.org.People[1].Title = new("Staff engineer")
	if changed := f.plan(t, csv); changed.Hash == first.Hash {
		t.Error("the hash did not change with the organization")
	}
}

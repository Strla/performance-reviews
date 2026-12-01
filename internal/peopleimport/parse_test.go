package peopleimport

import (
	"fmt"
	"strings"
	"testing"
)

// thirtyPeople is a company of 30 in three levels, reports listed before their managers.
func thirtyPeople() [][]string {
	rows := [][]string{{"email", "name", "job_title", "department", "manager_email", "role"}}
	for i := 29; i >= 0; i-- {
		manager := ""
		switch {
		case i >= 10:
			manager = fmt.Sprintf("p%02d@example.com", i%3+1)
		case i >= 1:
			manager = "p00@example.com"
		}
		role := "member"
		if i == 0 {
			role = "admin"
		}
		rows = append(rows, []string{fmt.Sprintf("p%02d@example.com", i), fmt.Sprintf("Person %02d", i), "Engineer", "Engineering", manager, role})
	}
	return rows
}

func join(rows [][]string, delimiter, newline string) string {
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = strings.Join(row, delimiter)
	}
	return strings.Join(lines, newline) + newline
}

func TestParseReadsWhatExcelWrites(t *testing.T) {
	t.Parallel()

	rows := thirtyPeople()
	want := Parse(join(rows, ",", "\n"))
	if len(want.Problems) > 0 || len(want.Rows) != 30 || want.Delimiter != ',' {
		t.Fatalf("the plain file: %+v", want)
	}

	tests := []struct {
		name string
		text string
	}{
		{"semicolons and CRLF with a byte-order mark, as Excel's CSV UTF-8 in Croatia", "\ufeff" + join(rows, ";", "\r\n")},
		{"a sep= line", "sep=;\r\n" + join(rows, ";", "\r\n")},
		{"a byte-order mark before a sep= line", "\ufeffsep=;\r\n" + join(rows, ";", "\r\n")},
		{"tabs", join(rows, "\t", "\n")},
		{"bare carriage returns, as old Excel for Mac", join(rows, ",", "\r")},
		{"spaces after the separators", join(rows, ", ", "\n")},
		{"blank lines and rows of empty cells", join(rows[:10], ",", "\n") + "\n,,,,,\n" + join(rows[10:], ",", "\n")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := Parse(test.text)
			if len(got.Problems) > 0 || len(got.Rows) != len(want.Rows) {
				t.Fatalf("problems %+v, %d rows; want %d rows", got.Problems, len(got.Rows), len(want.Rows))
			}
			for i := range got.Rows {
				a, b := got.Rows[i], want.Rows[i]
				if a.Email != b.Email || a.Name != b.Name || a.Title != b.Title || a.Department != b.Department || a.ManagerEmail != b.ManagerEmail || a.Role != b.Role || len(a.Problems) > 0 {
					t.Fatalf("row %d = %+v, want %+v", i, a, b)
				}
			}
		})
	}
}

func TestParseRefusesFiles(t *testing.T) {
	t.Parallel()

	header := "email,name\n"
	tests := []struct {
		name  string
		text  string
		want  Code
		count int
		value string
	}{
		{"empty", "  \n", CodeEmpty, 0, ""},
		{"an Excel workbook", "PK\x03\x04rest of a zip", CodeWorkbook, 0, ""},
		{"UTF-16", "e\x00m\x00a\x00i\x00l\x00", CodeUTF16, 0, ""},
		{"Windows-1250 read as UTF-8", header + "ana@example.com,Ana\nivan@example.com,Ivan Starčevi\ufffd\n", CodeNotUTF8, 3, ""},
		{"no header", "ana@example.com,Ana\n", CodeNoHeader, 0, "ana@example.com,Ana"},
		{"no name column", "email,job_title\nana@example.com,CEO\n", CodeMissingColumn, 0, ""},
		{"two manager columns", "email,name,manager,manager_email\n", CodeDuplicateColumn, 0, "manager, manager_email"},
		{"a name and name parts", "email,name,first_name\n", CodeDuplicateColumn, 0, ""},
		{"an unclosed quote", header + "ana@example.com,Ana\nbo@example.com,\"Bo\n", CodeQuote, 3, ""},
		{"only a header", header, CodeNoPeople, 0, ""},
		{"too many rows", header + strings.Repeat("x@example.com,X\n", MaxRows+1), CodeTooManyRows, MaxRows, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := Parse(test.text)
			if len(got.Problems) != 1 || got.Problems[0].Code != test.want || got.Problems[0].Count != test.count || (test.value != "" && got.Problems[0].Value != test.value) {
				t.Errorf("problems = %+v, want one %s (count %d, value %q)", got.Problems, test.want, test.count, test.value)
			}
			if len(got.Rows) > 0 {
				t.Errorf("a refused file has %d rows", len(got.Rows))
			}
		})
	}
}

func TestParseHeaders(t *testing.T) {
	t.Parallel()

	got := Parse("Work Email [Required],First Name,Last Name,Title,Manager,Hire date\n Ana@Bücher.de , Ana , Kovač ,CEO,,2026-01-05\n")
	if len(got.Problems) > 0 || len(got.Rows) != 1 {
		t.Fatalf("problems %+v, rows %+v", got.Problems, got.Rows)
	}
	row := got.Rows[0]
	if row.Email != "Ana@bücher.de" || row.Name != "Ana Kovač" || row.Title != "CEO" || row.Line != 2 {
		t.Errorf("row = %+v", row)
	}
	if !got.Present[FieldTitle] || !got.Present[FieldManagerEmail] || got.Present[FieldDepartment] || got.Present[FieldRole] {
		t.Errorf("present = %v, want title and manager, not department or role", got.Present)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != CodeIgnoredColumns || got.Warnings[0].Value != "Hire date" {
		t.Errorf("warnings = %+v, want Hire date ignored", got.Warnings)
	}
}

func TestParseRows(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		row   string
		want  Code
		field Field
	}{
		{"no address", ",Ana,,", CodeEmailMissing, FieldEmail},
		{"not an address", "ana,Ana,,", CodeEmailInvalid, FieldEmail},
		{"no name", "ana@example.com,,,", CodeNameMissing, FieldName},
		{"a name too long", "ana@example.com," + strings.Repeat("a", 201) + ",,", CodeTooLong, FieldName},
		{"a line break in a name", "ana@example.com,\"Ana\nKovač\",,", CodeUnreadable, FieldName},
		{"a manager's name instead of an address", "ana@example.com,Ana,Bo Horvat,", CodeManagerInvalid, FieldManagerEmail},
		{"an unknown role", "ana@example.com,Ana,,owner", CodeRoleInvalid, FieldRole},
		{"more values than columns", "ana@example.com,Ana,,member,extra", CodeTooManyValues, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got := Parse("email,name,manager_email,role\n" + test.row + "\n")
			if len(got.Problems) > 0 || len(got.Rows) != 1 {
				t.Fatalf("problems %+v, rows %+v", got.Problems, got.Rows)
			}
			problems := got.Rows[0].Problems
			if len(problems) != 1 || problems[0].Code != test.want || problems[0].Field != test.field {
				t.Errorf("problems = %+v, want %s on %q", problems, test.want, test.field)
			}
		})
	}
}

func TestParseCountsLinesAsASpreadsheetDoes(t *testing.T) {
	t.Parallel()

	got := Parse("sep=,\nemail,name\nana@example.com,\"Ana\nKovač\"\n\nbo@example.com,Bo\n")
	if len(got.Rows) != 2 || got.Rows[0].Line != 3 || got.Rows[1].Line != 6 {
		t.Errorf("rows = %+v, want lines 3 and 6", got.Rows)
	}
}

func TestFoldFoldsASCIIOnly(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"Ana@Example.COM":   "ana@example.com",
		"admİn@example.com": "admİn@example.com",
		"Željko@example.hr": "Željko@example.hr",
	}
	for email, want := range tests {
		if got := Fold(email); got != want {
			t.Errorf("Fold(%q) = %q, want %q", email, got, want)
		}
	}
}

package peopleimport

import (
	"bytes"
	"strings"
	"testing"
)

func TestWrite(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	rows := [][]string{Header(), {"ana@example.com", "=HYPERLINK(\"http://x\")", "Engineer; lead", "", "", "admin"}, {"bo@example.com", "-Bo", "＝1+1", "", "", "member"}}
	if err := Write(&out, ';', rows); err != nil {
		t.Fatal(err)
	}

	want := "\ufeffemail;name;job_title;department;manager_email;role\r\n" +
		"ana@example.com;\"\t=HYPERLINK(\"\"http://x\"\")\";\"Engineer; lead\";;;admin\r\n" +
		"bo@example.com;\"\t-Bo\";\"\t＝1+1\";;;member\r\n"
	if got := out.String(); got != want {
		t.Errorf("Write =\n%q\nwant\n%q", got, want)
	}
}

func TestWriteImportsBackUnchanged(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	rows := [][]string{Header(), {"ana@example.com", "=Ana", "@lead", "Engineering", "", "admin"}}
	if err := Write(&out, ',', rows); err != nil {
		t.Fatal(err)
	}

	file := Parse(out.String())
	if len(file.Problems) > 0 || len(file.Rows) != 1 {
		t.Fatalf("problems %+v, rows %+v", file.Problems, file.Rows)
	}
	if row := file.Rows[0]; row.Name != "=Ana" || row.Title != "@lead" || strings.ContainsRune(row.Name, '\t') {
		t.Errorf("row = %+v, want the values without the tabs", row)
	}
}

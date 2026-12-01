// Package peopleimport reads a CSV file of people, plans what importing it would change in an organization, and
// writes CSV files of people. It touches no database: the API loads the organization, asks for a plan, and applies
// it in one transaction.
//
// A file has a header row, then one person per row, matched to the organization's people by email address. Excel
// saves CSV with a comma or, in much of Europe, a semicolon; with a byte-order mark when it saves "CSV UTF-8"; and
// sometimes with a "sep=" first line. All of those are read. A file in another encoding is refused rather than
// guessed at, since letters such as č or ß would come out wrong.
package peopleimport

import (
	"encoding/csv"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/strla/performance-reviews/internal/emailaddress"
)

// MaxRows is the most people one import may have: twice the size the app is made for, small enough for one
// transaction and one preview.
const MaxRows = 2000

// maxTextLength is the most characters a name, a job title or a department may have, as everywhere in the app.
const maxTextLength = 200

// Field is a column the import knows.
type Field string

// The columns, as the template names them.
const (
	FieldEmail        Field = "email"
	FieldName         Field = "name"
	FieldTitle        Field = "job_title"
	FieldDepartment   Field = "department"
	FieldManagerEmail Field = "manager_email"
	FieldRole         Field = "role"
	fieldFirstName    Field = "first_name"
	fieldLastName     Field = "last_name"
)

// Columns are the template's columns, in order.
var Columns = []Field{FieldEmail, FieldName, FieldTitle, FieldDepartment, FieldManagerEmail, FieldRole}

// aliases are the other column names the import accepts, after normalizing (see normalizeHeader), taken from the
// names Lattice documents for its own import.
var aliases = map[string]Field{
	"email": FieldEmail, "email_address": FieldEmail, "work_email": FieldEmail, "e_mail": FieldEmail,
	"name": FieldName, "full_name": FieldName, "display_name": FieldName,
	"first_name": fieldFirstName, "last_name": fieldLastName,
	"job_title": FieldTitle, "title": FieldTitle, "position": FieldTitle,
	"department":    FieldDepartment,
	"manager_email": FieldManagerEmail, "manager": FieldManagerEmail, "manager_email_address": FieldManagerEmail,
	"managers_email": FieldManagerEmail, "supervisor_email": FieldManagerEmail,
	"role": FieldRole,
}

// Code says what is wrong with a file or a row, or what a warning is about. The pages turn it into a sentence.
type Code string

// What can be wrong with a whole file.
const (
	CodeEmpty           Code = "empty"
	CodeWorkbook        Code = "workbook"
	CodeUTF16           Code = "utf16"
	CodeNotUTF8         Code = "not-utf8"
	CodeNoHeader        Code = "no-header"
	CodeMissingColumn   Code = "missing-column"
	CodeDuplicateColumn Code = "duplicate-column"
	CodeQuote           Code = "quote"
	CodeTooManyRows     Code = "too-many-rows"
	CodeNoPeople        Code = "no-people"
	CodeIgnoredColumns  Code = "ignored-columns"
)

// What can be wrong with a row.
const (
	CodeEmailMissing      Code = "email-missing"
	CodeEmailInvalid      Code = "email-invalid"
	CodeEmailDuplicate    Code = "email-duplicate"
	CodeNameMissing       Code = "name-missing"
	CodeTooLong           Code = "too-long"
	CodeUnreadable        Code = "unreadable"
	CodeManagerInvalid    Code = "manager-invalid"
	CodeTooManyValues     Code = "too-many-values"
	CodeRoleInvalid       Code = "role-invalid"
	CodeManagerSelf       Code = "manager-self"
	CodeManagerUnknown    Code = "manager-unknown"
	CodeManagerInactive   Code = "manager-inactive"
	CodeManagerLoop       Code = "manager-loop"
	CodeLastAdmin         Code = "last-admin"
	CodeOwnAdminRole      Code = "own-admin-role"
	CodeNotReactivated    Code = "not-reactivated"
	CodeNewDepartment     Code = "new-department"
	CodeNameOfSomeoneElse Code = "name-of-someone-else"
)

// Issue is something wrong with a file or a row, or a warning about it, with what the sentence needs.
type Issue struct {
	Code Code
	// Field is the column the issue is about, if any.
	Field Field
	// Value is the value at fault, or a name such as a department's.
	Value string
	// Lines are the other lines the issue involves, such as those with the same address.
	Lines []int
	// Count is a number the sentence needs, such as how many rows a file has.
	Count int
}

// Row is one person as the file has them: trimmed, the addresses normalized, empty cells as "".
type Row struct {
	// Line is the row's line in the file, as a spreadsheet numbers it, the header being line 1.
	Line         int
	Email        string
	Name         string
	Title        string
	Department   string
	ManagerEmail string
	Role         string
	Problems     []Issue
}

// File is a read file: its rows, which columns it has, and what is wrong with it as a whole. A file with Problems
// has no rows worth planning.
type File struct {
	Delimiter rune
	Present   map[Field]bool
	Rows      []Row
	Problems  []Issue
	Warnings  []Issue
}

// Parse reads text, the file as UTF-8 text. A browser that reads a file in another encoding as UTF-8 puts the
// replacement character U+FFFD for each byte it cannot read, which is how such a file is recognized.
func Parse(text string) File {
	text = strings.TrimPrefix(text, "\ufeff")
	switch {
	case strings.TrimSpace(text) == "":
		return File{Problems: []Issue{{Code: CodeEmpty}}}
	case strings.HasPrefix(text, "PK\x03\x04"):
		return File{Problems: []Issue{{Code: CodeWorkbook}}}
	case strings.ContainsRune(text, 0):
		// UTF-16 text read as UTF-8 has a NUL after every ASCII letter.
		return File{Problems: []Issue{{Code: CodeUTF16}}}
	case !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError):
		return File{Problems: []Issue{{Code: CodeNotUTF8, Count: lineOf(text, firstBadRune(text))}}}
	}

	// A file whose lines end in a bare carriage return, as old Excel for Mac wrote, has no line feeds at all.
	if !strings.Contains(text, "\n") {
		text = strings.ReplaceAll(text, "\r", "\n")
	}

	// Excel reads a first line "sep=;" as the separator; the line itself is no row.
	linesBefore := 0
	delimiter := rune(0)
	if first, rest, found := strings.Cut(text, "\n"); found || first != "" {
		first = strings.TrimRight(first, "\r")
		if len(first) > 4 && strings.EqualFold(first[:4], "sep=") {
			if r, size := utf8.DecodeRuneInString(first[4:]); size == len(first)-4 && r != utf8.RuneError {
				delimiter, text, linesBefore = r, rest, 1
			}
		}
	}
	if delimiter == 0 {
		delimiter = detectDelimiter(text)
	}

	return read(text, delimiter, linesBefore)
}

func firstBadRune(text string) int {
	for i, r := range text {
		if r == utf8.RuneError {
			return i
		}
	}
	return len(text)
}

func lineOf(text string, offset int) int {
	return strings.Count(text[:offset], "\n") + 1
}

// detectDelimiter picks the separator whose reading of the first row finds an email column and the most known
// columns; a comma when none does, so that the missing column is what gets reported.
func detectDelimiter(text string) rune {
	best, bestKnown := ',', -1
	for _, candidate := range []rune{',', ';', '\t'} {
		reader := csv.NewReader(strings.NewReader(text))
		reader.Comma, reader.FieldsPerRecord, reader.LazyQuotes = candidate, -1, true
		header, err := reader.Read()
		if err != nil {
			continue
		}
		known, hasEmail := 0, false
		for _, name := range header {
			if field, ok := aliases[normalizeHeader(name)]; ok {
				known++
				hasEmail = hasEmail || field == FieldEmail
			}
		}
		if hasEmail && known > bestKnown {
			best, bestKnown = candidate, known
		}
	}
	return best
}

// normalizeHeader makes "Manager Email", "manager-email" and "Manager_Email [required]" the same name.
func normalizeHeader(name string) string {
	name = strings.TrimSpace(strings.TrimPrefix(name, "\ufeff"))
	if i := strings.IndexByte(name, '['); i > 0 {
		name = strings.TrimSpace(name[:i])
	}
	var b strings.Builder
	underscore := false
	for _, r := range name {
		switch r {
		case ' ', '-', '.', '_':
			underscore = b.Len() > 0
		default:
			if underscore {
				b.WriteByte('_')
				underscore = false
			}
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

func read(text string, delimiter rune, linesBefore int) File {
	file := File{Delimiter: delimiter, Present: map[Field]bool{}}
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = delimiter
	reader.FieldsPerRecord = -1
	// Leading spaces are trimmed so that `a, "Horvat, Ana"` reads; with tabs as separators that would swallow empty
	// cells, so not then.
	reader.TrimLeadingSpace = delimiter != '\t'

	header, err := reader.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return File{Problems: []Issue{{Code: CodeEmpty}}}
		}
		return File{Problems: []Issue{quoteProblem(err, linesBefore)}}
	}

	columns, problems, ignored := mapHeader(header)
	if len(problems) > 0 {
		return File{Problems: problems}
	}
	for _, field := range columns {
		if field != "" {
			file.Present[field] = true
		}
	}
	if file.Present[fieldFirstName] || file.Present[fieldLastName] {
		file.Present[FieldName] = true
	}
	if !file.Present[FieldEmail] {
		return File{Problems: []Issue{{Code: CodeNoHeader, Value: firstLine(text)}}}
	}
	if !file.Present[FieldName] {
		return File{Problems: []Issue{{Code: CodeMissingColumn, Field: FieldName}}}
	}
	if len(ignored) > 0 {
		file.Warnings = append(file.Warnings, Issue{Code: CodeIgnoredColumns, Value: strings.Join(ignored, ", ")})
	}

	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return File{Problems: []Issue{quoteProblem(err, linesBefore)}}
		}
		if blank(record) {
			continue
		}
		if len(file.Rows) == MaxRows {
			return File{Problems: []Issue{{Code: CodeTooManyRows, Count: MaxRows}}}
		}

		line, _ := reader.FieldPos(0)
		file.Rows = append(file.Rows, readRow(record, columns, line+linesBefore))
	}

	if len(file.Rows) == 0 {
		return File{Problems: []Issue{{Code: CodeNoPeople}}}
	}
	return file
}

// mapHeader maps each column of the header to a field, "" for a column the import ignores, and reports the
// problems with the header and the names of the columns it ignores.
func mapHeader(header []string) ([]Field, []Issue, []string) {
	columns := make([]Field, len(header))
	seen := map[Field]string{}
	var problems []Issue
	var ignored []string
	for i, name := range header {
		normalized := normalizeHeader(name)
		field, known := aliases[normalized]
		switch {
		case normalized == "":
			// A column without a name is checked row by row: empty, as Excel leaves past the last column, is fine.
			columns[i] = ""
		case !known:
			ignored = append(ignored, strings.TrimSpace(name))
		case seen[field] != "":
			problems = append(problems, Issue{Code: CodeDuplicateColumn, Field: field, Value: seen[field] + ", " + strings.TrimSpace(name)})
		default:
			columns[i] = field
			seen[field] = strings.TrimSpace(name)
		}
	}
	if seen[FieldName] != "" && (seen[fieldFirstName] != "" || seen[fieldLastName] != "") {
		problems = append(problems, Issue{Code: CodeDuplicateColumn, Field: FieldName, Value: seen[FieldName] + ", " + seen[fieldFirstName] + seen[fieldLastName]})
	}
	return columns, problems, ignored
}

func quoteProblem(err error, linesBefore int) Issue {
	var parseError *csv.ParseError
	if errors.As(err, &parseError) {
		return Issue{Code: CodeQuote, Count: parseError.StartLine + linesBefore}
	}
	return Issue{Code: CodeQuote}
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) > 80 {
		line = string([]rune(line)[:80]) + "…"
	}
	return line
}

func blank(record []string) bool {
	for _, value := range record {
		if strings.TrimSpace(value) != "" {
			return false
		}
	}
	return true
}

func readRow(record []string, columns []Field, line int) Row {
	row := Row{Line: line}
	var firstName, lastName string
	for i, value := range record {
		value = strings.TrimSpace(value)
		if i >= len(columns) {
			if value != "" {
				row.Problems = appendOnce(row.Problems, Issue{Code: CodeTooManyValues})
			}
			continue
		}
		switch columns[i] {
		case FieldEmail:
			row.Email = value
		case FieldName:
			row.Name = value
		case fieldFirstName:
			firstName = value
		case fieldLastName:
			lastName = value
		case FieldTitle:
			row.Title = value
		case FieldDepartment:
			row.Department = value
		case FieldManagerEmail:
			row.ManagerEmail = value
		case FieldRole:
			row.Role = strings.ToLower(value)
		case "":
			if value != "" {
				row.Problems = appendOnce(row.Problems, Issue{Code: CodeTooManyValues})
			}
		}
	}
	if row.Name == "" {
		row.Name = strings.TrimSpace(firstName + " " + lastName)
	}

	row.check()
	return row
}

func appendOnce(issues []Issue, issue Issue) []Issue {
	for _, existing := range issues {
		if existing.Code == issue.Code && existing.Field == issue.Field {
			return issues
		}
	}
	return append(issues, issue)
}

// check normalizes the row's addresses and reports what is wrong with its values on their own.
func (r *Row) check() {
	switch email, ok := emailaddress.Normalize(r.Email); {
	case r.Email == "":
		r.Problems = append(r.Problems, Issue{Code: CodeEmailMissing, Field: FieldEmail})
	case !ok:
		r.Problems = append(r.Problems, Issue{Code: CodeEmailInvalid, Field: FieldEmail, Value: r.Email})
	default:
		r.Email = email
	}

	if r.Name == "" {
		r.Problems = append(r.Problems, Issue{Code: CodeNameMissing, Field: FieldName})
	}
	for _, text := range []struct {
		field Field
		value string
	}{{FieldName, r.Name}, {FieldTitle, r.Title}, {FieldDepartment, r.Department}} {
		if utf8.RuneCountInString(text.value) > maxTextLength {
			r.Problems = append(r.Problems, Issue{Code: CodeTooLong, Field: text.field, Count: maxTextLength})
		}
		if !readable(text.value) {
			r.Problems = append(r.Problems, Issue{Code: CodeUnreadable, Field: text.field})
		}
	}

	if r.ManagerEmail != "" {
		if email, ok := emailaddress.Normalize(r.ManagerEmail); ok {
			r.ManagerEmail = email
		} else {
			r.Problems = append(r.Problems, Issue{Code: CodeManagerInvalid, Field: FieldManagerEmail, Value: r.ManagerEmail})
		}
	}

	if r.Role != "" && r.Role != "admin" && r.Role != "member" {
		r.Problems = append(r.Problems, Issue{Code: CodeRoleInvalid, Field: FieldRole, Value: r.Role})
	}
}

// readable reports whether text has no control or bidirectional formatting characters, as the API requires.
func readable(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

// Fold is the form in which the database compares email addresses and department names: ASCII letters
// lowercased, nothing else changed (lower(x COLLATE "C")). strings.ToLower would also change letters such as the
// Turkish İ, and EqualFold would fold the Kelvin sign into k, so Go and the database could disagree on whether two
// addresses are one.
func Fold(text string) string {
	b := []byte(text)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

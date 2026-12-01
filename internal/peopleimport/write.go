package peopleimport

import (
	"encoding/csv"
	"io"
	"strings"
)

// formulaStarts are the first characters with which a spreadsheet may take a cell for a formula, including the
// full-width forms some locales read the same way (OWASP, "CSV Injection").
const formulaStarts = "=+-@＝＋－＠"

// Write writes rows as a CSV file that Excel opens as it should: UTF-8 with a byte-order mark, which Excel needs
// to read UTF-8, lines ending in CRLF, and delimiter between the values, a semicolon for Excel in most of Europe.
// It writes no "sep=" line, which can make Excel ignore the byte-order mark.
//
// A value that a spreadsheet would run as a formula, such as a name starting with "=", gets a tab in front inside
// its quotes: OWASP's advice for Excel, which a single quote does not survive saving and reopening. Importing the
// file again trims the tab, so a file the app wrote imports back unchanged. Every CSV file the app writes goes
// through here.
func Write(w io.Writer, delimiter rune, rows [][]string) error {
	if _, err := io.WriteString(w, "\ufeff"); err != nil {
		return err
	}

	writer := csv.NewWriter(w)
	writer.Comma = delimiter
	writer.UseCRLF = true
	for _, row := range rows {
		safe := make([]string, len(row))
		for i, value := range row {
			safe[i] = defuse(value)
		}
		if err := writer.Write(safe); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func defuse(value string) string {
	for _, start := range formulaStarts {
		if strings.HasPrefix(value, string(start)) {
			return "\t" + value
		}
	}
	return value
}

// Header is the template's header row.
func Header() []string {
	header := make([]string, len(Columns))
	for i, field := range Columns {
		header[i] = string(field)
	}
	return header
}

package httpapi

import (
	"strings"
	"testing"
	"time"

	"gocms/api/internal/auth"
)

// quotingCells reads text as a spreadsheet does that splits on sep: a quote
// opens a quoted part only where a cell starts, and text after its end joins it.
func quotingCells(text string, sep rune) []string {
	var cells []string
	var cell strings.Builder
	const atStart, plain, quoted, closing = 0, 1, 2, 3
	state := atStart
	for _, r := range text {
		if state == quoted {
			if r == '"' {
				state = closing
			} else {
				cell.WriteRune(r)
			}
			continue
		}
		switch {
		case r == '"' && state == atStart:
			state = quoted
		case r == '"' && state == closing:
			cell.WriteRune(r)
			state = quoted
		case r == sep || r == '\n' || r == '\r':
			cells = append(cells, cell.String())
			cell.Reset()
			state = atStart
		default:
			cell.WriteRune(r)
			state = plain
		}
	}
	return append(cells, cell.String())
}

// plainCells reads text as a program does that splits on sep wherever it
// stands and then takes quotes off.
func plainCells(text string, sep rune) []string {
	cells := strings.FieldsFunc(text, func(r rune) bool { return r == sep || r == '\n' || r == '\r' })
	for i, cell := range cells {
		cells[i] = strings.ReplaceAll(cell, `"`, "")
	}
	return cells
}

// formulaCell returns a cell that a program splitting on commas, semicolons or
// tabs would run as a formula, or "".
func formulaCell(text string) string {
	for _, sep := range ",;\t" {
		for _, cells := range [][]string{quotingCells(text, sep), plainCells(text, sep)} {
			for _, cell := range cells {
				if start := strings.TrimSpace(cell); start != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(start)[0]) {
					return cell
				}
			}
		}
	}
	return ""
}

func TestLoginHistoryCSVHoldsNoFormula(t *testing.T) {
	const formula = "=1+1"
	// The check itself must see a formula in each reading.
	for _, text := range []string{`a,=1`, `a;=1`, "a\t=1", "a\n=1", "a\r=1", `"X;""=1+1"`, "a; =1", `"a""b";"=1"`} {
		if formulaCell(text) == "" {
			t.Fatalf("no formula seen in %q", text)
		}
	}

	export := func(e auth.LoginHistoryEntry) string {
		t.Helper()
		e.CreatedAt = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
		body, err := loginHistoryCSV([]auth.LoginHistoryEntry{e, e})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	// Full-width signs, a no-break space and a tab behind a separator.
	for _, agent := range []string{"X;＝1+1", "X;＋1", "X;－1", "X,＠SUM(A1)", "X;\u00a0=1+1", "X;\t=1+1", "X;\t\"=1+1", "X\t\u00a0＝1"} {
		if cell := formulaCell(export(auth.LoginHistoryEntry{UserAgent: agent})); cell != "" {
			t.Errorf("user agent %q exports the formula %q", agent, cell)
		}
	}
	for _, e := range []auth.LoginHistoryEntry{{Method: formula}, {ProviderKey: formula}, {ProviderName: formula}, {Device: formula}, {IPAddress: formula}, {UserAgent: formula}} {
		if cell := formulaCell(export(e)); cell != "" {
			t.Errorf("%+v exports the formula %q", e, cell)
		}
	}

	// Every text of up to five of these characters, placed before the formula.
	var try func(before string, left int) bool
	try = func(before string, left int) bool {
		agent := "X" + before + formula
		for _, agent := range []string{agent, agent[1:]} {
			if cell := formulaCell(export(auth.LoginHistoryEntry{UserAgent: agent})); cell != "" {
				t.Errorf("user agent %q exports the formula %q", agent, cell)
				return false
			}
		}
		if left == 0 {
			return true
		}
		for _, r := range "\",;\t\r\n a" {
			if !try(before+string(r), left-1) {
				return false
			}
		}
		return true
	}
	try("", 5)
}

package httpapi

import "regexp"

// csvFormulaStart finds where a cell would start with a formula. Some regions
// split a CSV file on semicolons or tabs, so the text after one can open a cell
// too, also behind spaces and quotes.
var csvFormulaStart = regexp.MustCompile(`(^|[;\t\r\n])([\f "]*[=+\-@])`)

// csvPlainText puts an apostrophe before each place where a spreadsheet would
// run s, which a visitor wrote, as a formula. The cell then shows as text.
func csvPlainText(s string) string {
	return csvFormulaStart.ReplaceAllString(s, "$1'$2")
}

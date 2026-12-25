package httpapi

import "regexp"

// csvFormulaStart finds where a cell would start with a formula. Some regions
// split a CSV file on semicolons, so the text after one can open a cell too, also
// behind quotes.
var csvFormulaStart = regexp.MustCompile(`(^|[;\t\r\n])([\s"]*[=+\-@])`)

// csvPlainText puts an apostrophe before each place where a spreadsheet would
// run s, which a visitor wrote, as a formula. The cell then shows as text.
func csvPlainText(s string) string {
	return csvFormulaStart.ReplaceAllString(s, "$1'$2")
}

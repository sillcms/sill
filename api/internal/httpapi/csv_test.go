package httpapi

import (
	"bytes"
	"encoding/csv"
	"testing"

	"gocms/api/internal/redirects"
)

func TestNotFoundExportHasNoFormulas(t *testing.T) {
	const plain = "/a=b/c-d/@me/+1/;x/"
	for text, want := range map[string]string{
		"/x/;=1+1/":                             "/x/;'=1+1/",
		"/x/; @SUM(A1)/":                        "/x/;' @SUM(A1)/",
		"/x/;-1;+1/":                            "/x/;'-1;'+1/",
		"=HYPERLINK(\"https://a.example\")":     "'=HYPERLINK(\"https://a.example\")",
		"https://a.example/;=1+1":               "https://a.example/;'=1+1",
		"https://a.example/;\"=1+1":             "https://a.example/;'\"=1+1",
		"\t=1+1":                                "\t'=1+1",
		"/x/;\t=1+1/":                           "/x/;\t'=1+1/",
		"/x/;\" \t\" =1+1/":                     "/x/;\" \t'\" =1+1/",
		plain:                                   plain,
		"https://a.example/?" + plain + "#=a;b": "https://a.example/?" + plain + "#=a;b",
	} {
		body, err := notFoundCSV([]redirects.NotFound{{Path: text, Referrer: text}})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if got := rows[1]; got[0] != want || got[5] != want {
			t.Errorf("%q: path cell %q, referrer cell %q, want %q", text, got[0], got[5], want)
		}
	}
}

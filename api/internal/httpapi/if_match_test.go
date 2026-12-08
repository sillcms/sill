package httpapi

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/content"
)

func TestParseIfMatch(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{`"3"`, 3, true},
		{`"42"`, 42, true},
		{`3`, 0, false},
		{`"3`, 0, false},
		{`3"`, 0, false},
		{`"abc"`, 0, false},
		{`""`, 0, false},
		{`"`, 0, false},
		{`"0"`, 0, false},
		{`"03"`, 0, false},
		{`"-3"`, 0, false},
		{`"+3"`, 0, false},
		{`" 3"`, 0, false},
		{`"3", "4"`, 0, false},
		{`W/"3"`, 0, false},
		{`*`, 0, false},
		{`"99999999999999999999"`, 0, false},
	}
	for _, tc := range cases {
		got, ok := parseIfMatch(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseIfMatch(%s) = %d, %v, want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// Each route that takes If-Match refuses a version that is not quoted, even
// when the number is the current version.
func TestIfMatchRoutesRefuseUnquotedVersion(t *testing.T) {
	app, pool := testApp(t)
	editor := tokenFor(t, pool, "editor")
	e := publishedPage(t, app, editor, "ifmatch-"+uuid.NewString()[:8], "Live")
	status, raw := putEntry(t, app, pool, e.ID, editor, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Pending"})
	if status != http.StatusOK {
		t.Fatalf("save draft: %d %s", status, raw)
	}
	saved := decodeData[content.Entry](t, raw)
	unquoted := http.Header{"If-Match": {strconv.Itoa(saved.Version)}}
	path := "/api/v1/admin/entries/" + e.ID.String()

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, path, map[string]any{"type": "page", "slug": e.Slug, "lang": "en", "title": "Again"}},
		{http.MethodPost, path + "/draft/publish", nil},
		{http.MethodDelete, path + "/draft", nil},
	}
	for _, r := range routes {
		status, raw, _ := apiRequestHeader(t, app, r.method, r.path, editor, r.body, unquoted)
		if status != http.StatusBadRequest {
			t.Errorf("%s %s with If-Match %s: %d %s, want 400", r.method, r.path, unquoted.Get("If-Match"), status, raw)
		}
	}
	status, raw = apiRequest(t, app, http.MethodGet, path, editor, nil)
	if got := decodeData[content.Entry](t, raw); status != http.StatusOK || got.Version != saved.Version || got.Title != "Pending" {
		t.Fatalf("after refused requests: %d version %d title %q, want version %d title Pending", status, got.Version, got.Title, saved.Version)
	}
}

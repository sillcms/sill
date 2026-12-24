package settings

import (
	"strings"
	"testing"
)

func TestAddressPurgeSummary(t *testing.T) {
	long := "/" + strings.Repeat("é", 299)
	for _, tc := range []struct {
		name  string
		paths []string
		want  string
	}{
		{"one", []string{"/about"}, "Purged the address /about"},
		{"all listed", []string{"/a", "/b"}, "Purged 2 addresses: /a, /b"},
		{"cut at the limit", []string{"/a", long, long, "/b"}, "Purged 4 addresses: /a, " + long + " and 2 more"},
	} {
		if got := addressPurgeSummary(tc.paths); got != tc.want {
			t.Errorf("%s: summary = %q, want %q", tc.name, got, tc.want)
		}
	}
}

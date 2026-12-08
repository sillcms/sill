package httpapi

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
)

var updateRoutes = flag.Bool("update-routes", false, "rewrite testdata/routes.golden")

// The golden file pins every route, its registration order and its handler
// count, so moving registrations between functions cannot drop a route,
// reorder middleware or lose a capability check unnoticed.
func TestRouteTableGolden(t *testing.T) {
	var b strings.Builder
	for _, r := range New(Deps{TwoFactorEnabled: true}).GetRoutes() {
		fmt.Fprintf(&b, "%s %s %d\n", r.Method, r.Path, len(r.Handlers))
	}
	const golden = "testdata/routes.golden"
	if *updateRoutes {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != string(want) {
		t.Errorf("route table changed; rerun with -update-routes only if the change is intended\ngot:\n%s", got)
	}
}

package httpapi_test

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/testdb"
)

var updateGuards = flag.Bool("update-guards", false, "rewrite testdata/route_guards.golden")

// The golden file pins, for every admin route, whether each role (and a
// caller without credentials) is stopped by the guard with 401 or 403 or gets
// past it. The route table golden only counts handlers, so a swapped
// capability inside auth.Require would otherwise go unnoticed.
func TestAdminRouteGuardsGolden(t *testing.T) {
	app, pool := newApp(t, func(d *httpapi.Deps) {
		d.TwoFactorEnabled = true
		d.PasskeysEnabled = true
	})

	roles := make([]string, 0, len(auth.RoleCapabilities))
	for r := range auth.RoleCapabilities {
		roles = append(roles, string(r))
	}
	slices.Sort(roles)
	tokens := map[string]string{"none": ""}
	store := auth.NewStore(pool)
	for _, r := range roles {
		plaintext, _, err := store.CreateToken(t.Context(), testdb.User(t, pool, r), "guards", nil)
		if err != nil {
			t.Fatalf("create %s token: %v", r, err)
		}
		tokens[r] = plaintext
	}
	callers := append([]string{"none"}, roles...)

	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	seen := map[string]bool{}
	var lines []string
	for _, r := range app.GetRoutes() {
		if !slices.Contains(methods, r.Method) || !strings.HasPrefix(r.Path, "/api/v1/admin/") {
			continue
		}
		key := r.Method + " " + r.Path
		if seen[key] {
			continue
		}
		seen[key] = true

		segs := strings.Split(r.Path, "/")
		for i, s := range segs {
			if strings.HasPrefix(s, ":") {
				segs[i] = uuid.NewString()
			}
		}
		path := strings.Join(segs, "/")

		var b strings.Builder
		b.WriteString(key)
		for _, who := range callers {
			status, _ := request(t, app, r.Method, path, tokens[who], "{}")
			outcome := "passed"
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				outcome = fmt.Sprint(status)
			}
			fmt.Fprintf(&b, " %s=%s", who, outcome)
		}
		lines = append(lines, b.String())
	}
	slices.Sort(lines)
	got := strings.Join(lines, "\n") + "\n"

	const golden = "testdata/route_guards.golden"
	if *updateGuards {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("admin route guards changed; rerun with -update-guards only if the change is intended\ngot:\n%s", got)
	}
}

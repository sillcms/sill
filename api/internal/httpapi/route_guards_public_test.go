package httpapi_test

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// publicAdminRoutes are the admin routes that answer a caller without
// credentials on purpose. A new route that passes without credentials must
// either use auth.Require or be added here with a reason.
var publicAdminRoutes = map[string]string{
	"GET /api/v1/admin/password-reset/requirements": "the reset form needs the password rules before sign-in",
	"GET /api/v1/admin/session/oidc":                "tells the sign-in page whether single sign-on is on",
	"GET /api/v1/admin/session/oidc/callback":       "the identity provider redirects here before a session exists",
	"GET /api/v1/admin/session/oidc/callback/:key":  "a further identity provider redirects here before a session exists",
	"GET /api/v1/admin/session/oidc/start":          "starts single sign-on before a session exists",
	"GET /api/v1/admin/session/options":             "tells the sign-in page whether to offer Keep me signed in",
	"POST /api/v1/admin/session/passkey/begin":      "starts a passkey sign-in before a session exists",

	"POST /api/v1/admin/integrations/email/webhooks/:provider": "mail providers report returned mail; the handler checks their signature",
}

// minGuardedRoutes is a floor on the routes in the golden file, so a broken
// route walk cannot pass by finding nothing.
const minGuardedRoutes = 100

// unguardedProblems returns one message per golden row that passes without
// credentials and is not allowlisted, plus one if there are fewer rows than min.
func unguardedProblems(golden string, allow map[string]string, min int) []string {
	var problems []string
	rows := 0
	for _, line := range strings.Split(strings.TrimSpace(golden), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			problems = append(problems, "malformed route guard golden row: "+line)
			continue
		}
		rows++
		route := fields[0] + " " + fields[1]
		var results []string
		for _, f := range fields[2:] {
			if r, ok := strings.CutPrefix(f, "none="); ok {
				results = append(results, r)
			}
		}
		if len(results) != 1 || !slices.Contains([]string{"401", "403", "passed"}, results[0]) {
			problems = append(problems, "route guard golden row for "+route+" needs exactly one none= result of 401, 403 or passed; regenerate the golden")
			continue
		}
		if results[0] != "passed" {
			continue
		}
		if _, ok := allow[route]; !ok {
			problems = append(problems, "admin route "+route+" passes without credentials: add auth.Require, or add it to publicAdminRoutes with a reason")
		}
	}
	if rows < min {
		problems = append(problems, "route guard golden has fewer admin routes than the floor; the route walk is broken")
	}
	return problems
}

func TestAdminRoutesWithoutGuardAreAllowlisted(t *testing.T) {
	golden, err := os.ReadFile("testdata/route_guards.golden")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range unguardedProblems(string(golden), publicAdminRoutes, minGuardedRoutes) {
		t.Error(p)
	}
	for route := range publicAdminRoutes {
		if !strings.Contains(string(golden), route+" none=passed") {
			t.Errorf("publicAdminRoutes lists %s but the golden file no longer has it open; remove the entry", route)
		}
	}
}

func TestUnguardedProblemsNamesNewRoute(t *testing.T) {
	golden := "GET /api/v1/admin/a none=401 editor=passed\nPOST /api/v1/admin/new none=passed editor=passed\nGET /api/v1/admin/open none=passed editor=passed\n"
	got := unguardedProblems(golden, map[string]string{"GET /api/v1/admin/open": "test"}, 3)
	if len(got) != 1 || !strings.Contains(got[0], "POST /api/v1/admin/new") {
		t.Fatalf("problems = %v, want one naming POST /api/v1/admin/new", got)
	}
	for _, bad := range []string{"GET /api/v1/admin/x editor=passed", "GET /api/v1/admin/x none=401 none=passed", "GET /api/v1/admin/x none=teapot"} {
		if got := unguardedProblems(bad+"\n", nil, 1); len(got) != 1 || !strings.Contains(got[0], "exactly one none=") {
			t.Errorf("row %q: problems = %v, want one naming the missing result", bad, got)
		}
	}
	if got := unguardedProblems(golden, nil, 10); !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "floor") }) {
		t.Fatalf("problems = %v, want a floor failure", got)
	}
}

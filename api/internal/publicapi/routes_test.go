package publicapi

import "testing"

func TestCanonicalQueryKeepsOnlyContractInFixedOrder(t *testing.T) {
	values := map[string]string{
		"utm":             "ignored",
		QueryLimit:        "10",
		QueryLang:         "en",
		QueryResolveMedia: "true",
	}
	got := EntriesRoute.CanonicalQuery(func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
	if got != "lang=en&limit=10&resolve_media=true" {
		t.Fatalf("canonical query = %q", got)
	}
}

func TestQueryParameterMustBeInRouteContract(t *testing.T) {
	mustHaveQuery(Prefix+EntriesRoute.Path, QueryLimit)
	defer func() {
		if recover() == nil {
			t.Fatal("reading a parameter outside the route contract did not panic")
		}
	}()
	mustHaveQuery(Prefix+EntriesRoute.Path, QueryTaxonomy)
}

// Requests the API answers alike share a cache key.
func TestCanonicalQueryJoinsEqualRequests(t *testing.T) {
	for _, tc := range []struct {
		route  Route
		values map[string]string
		want   string
	}{
		{EntriesRoute, map[string]string{}, "limit=50"},
		{EntriesRoute, map[string]string{QueryLimit: "", QueryType: "", QueryResolveMedia: "false"}, "limit=50"},
		{EntriesRoute, map[string]string{QueryLimit: "0100"}, "limit=100"},
		{EntriesRoute, map[string]string{QueryLimit: "100000"}, "limit=100"},
		{SearchRoute, map[string]string{QueryQ: "go", QueryLimit: "51"}, "limit=50&q=go"},
		{SearchRoute, map[string]string{QueryQ: "go"}, "limit=20&q=go"},
		{EntriesRoute, map[string]string{QueryLimit: "none"}, "limit=none"},
	} {
		got := tc.route.CanonicalQuery(func(name string) (string, bool) {
			value, ok := tc.values[name]
			return value, ok
		})
		if got != tc.want {
			t.Errorf("%s %v = %q, want %q", tc.route.Path, tc.values, got, tc.want)
		}
	}
}

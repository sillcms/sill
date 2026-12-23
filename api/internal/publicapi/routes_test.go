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

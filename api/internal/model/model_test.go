package model_test

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/content"
	"gocms/api/internal/entryviews"
	"gocms/api/internal/model"
)

func event(fields ...model.Field) model.Type {
	return model.Type{
		Key: "event", Label: "Events", Singular: "event", Plural: "events", Icon: "calendar",
		URLPattern: "/events/{slug}", ListColumns: []string{"title"}, Fields: fields,
	}
}

func TestManifestShowsEveryKindWithItsOptions(t *testing.T) {
	small, large := model.Option{Value: "s", Label: "Small"}, model.Option{Value: "l", Label: "Large"}
	typ := event(
		model.Text("venue").Label("Place").Help("Where it happens").Required().Searchable().
			Default("Hall").MinLength(2).MaxLength(120).Pattern("^[A-Z]").Sortable(),
		model.Textarea("notes").Unique().AdminOnly().MaxLength(500),
		model.Number("seats").Sortable().NotTranslatable().Default(0).Min(0).Max(99.5),
		model.Boolean("sold_out").Default(false),
		model.Date("starts_on").Default("2027-01-31"),
		model.DateTime("doors_at").Default("2027-01-31T09:00:00Z"),
		model.Select("size", small, large).Default("s"),
		model.Multiselect("sizes", small, large).Default("s", "l").MinItems(1).MaxItems(2),
		model.URL("website").Default("https://example.com"),
		model.Email("contact").Default("info@example.com"),
		model.Media("poster").AllowedMIMETypes("image/*", "application/pdf"),
		model.Reference("parent", "event"),
		model.References("related", "event").MinItems(1).MaxItems(5),
	)
	typ.ListColumns = []string{"title", "venue", "starts_on"}
	typ.Drafts, typ.SEO = true, true
	m, err := model.New(typ)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(m.Manifest().Types, "", " ")
	if err != nil {
		t.Fatal(err)
	}

	const flags = `"required":false,"translatable":true,"searchable":false,"unique":false,"admin_only":false,"sortable":false`
	const options = `"options":[{"value":"s","label":"Small"},{"value":"l","label":"Large"}]`
	want := `[{"key":"event","label":"Events","singular":"event","plural":"events","icon":"calendar",
		"drafts":true,"revisions":false,"preview":false,"search":false,"seo":true,
		"url_pattern":"/events/{slug}","list_columns":["title","venue","starts_on"],"fields":[
		{"key":"venue","kind":"text","label":"Place","help":"Where it happens","required":true,"translatable":true,"searchable":true,"unique":false,"admin_only":false,"sortable":true,
			"default":"Hall","min_length":2,"max_length":120,"pattern":"^[A-Z]"},
		{"key":"notes","kind":"textarea","label":"Notes","required":false,"translatable":true,"searchable":false,"unique":true,"admin_only":true,"sortable":false,"max_length":500},
		{"key":"seats","kind":"number","label":"Seats","required":false,"translatable":false,"searchable":false,"unique":false,"admin_only":false,"sortable":true,"default":0,"min":0,"max":99.5},
		{"key":"sold_out","kind":"boolean","label":"Sold out",` + flags + `,"default":false},
		{"key":"starts_on","kind":"date","label":"Starts on",` + flags + `,"default":"2027-01-31"},
		{"key":"doors_at","kind":"datetime","label":"Doors at",` + flags + `,"default":"2027-01-31T09:00:00Z"},
		{"key":"size","kind":"select","label":"Size",` + flags + `,"default":"s",` + options + `},
		{"key":"sizes","kind":"multiselect","label":"Sizes",` + flags + `,"default":["s","l"],` + options + `,"min_items":1,"max_items":2},
		{"key":"website","kind":"url","label":"Website",` + flags + `,"default":"https://example.com"},
		{"key":"contact","kind":"email","label":"Contact",` + flags + `,"default":"info@example.com"},
		{"key":"poster","kind":"media","label":"Poster",` + flags + `,"allowed_mime_types":["image/*","application/pdf"]},
		{"key":"parent","kind":"reference","label":"Parent",` + flags + `,"target_type":"event"},
		{"key":"related","kind":"reference","label":"Related",` + flags + `,"min_items":1,"max_items":5,"target_type":"event","multiple":true}
		]}]`
	if g, w := normalize(t, string(got)), normalize(t, want); g != w {
		t.Errorf("manifest types =\n%s\nwant\n%s", g, w)
	}
}

func normalize(t *testing.T, raw string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	out, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPublicManifestDropsAdminOnlyFields(t *testing.T) {
	typ := event(model.Text("venue"), model.Text("cost_center").AdminOnly())
	typ.ListColumns = []string{"title", "cost_center", "venue"}
	m, err := model.New(typ)
	if err != nil {
		t.Fatal(err)
	}
	public := m.PublicManifest()
	if len(public.Types) != 1 || len(public.Types[0].Fields) != 1 || public.Types[0].Fields[0].Key != "venue" {
		t.Fatalf("public fields = %#v, want only venue", public.Types[0].Fields)
	}
	raw, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "cost_center") {
		t.Fatalf("public manifest = %s, want no admin-only field", raw)
	}
}

func TestPublicManifestHashCoversOnlyWhatItShows(t *testing.T) {
	public := func(fields ...model.Field) model.Manifest {
		t.Helper()
		m, err := model.New(event(fields...))
		if err != nil {
			t.Fatal(err)
		}
		return m.PublicManifest()
	}
	base := public(model.Text("venue").Help("Ask the front desk"))
	if raw, err := json.Marshal(base); err != nil || strings.Contains(string(raw), "front desk") {
		t.Errorf("public manifest = %s, %v, want no help text", raw, err)
	}
	for name, got := range map[string]model.Manifest{
		"an admin-only field": public(model.Text("venue"), model.Text("cost_center").AdminOnly()),
		"another help text":   public(model.Text("venue").Help("Ask the owner")),
	} {
		if got.ModelHash != base.ModelHash {
			t.Errorf("%s changed the public model_hash", name)
		}
	}
	if got := public(model.Text("venue").MaxLength(9)); got.ModelHash == base.ModelHash {
		t.Error("the public model_hash did not change with a public field")
	}
	plain, err := model.New(event(model.Text("venue")))
	if err != nil {
		t.Fatal(err)
	}
	if plain.PublicManifest().ModelHash != plain.Manifest().ModelHash {
		t.Error("with nothing to leave out, the public and admin model_hash differ")
	}
}

func TestTypesWithoutPages(t *testing.T) {
	paged, speaker := event(), event()
	paged.Search = true
	speaker.Key, speaker.URLPattern, speaker.Search = "speaker", "", true
	m, err := model.New(paged, speaker)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.PageTypeKeys(); !slices.Equal(got, []string{"event"}) {
		t.Errorf("types with pages = %v, want event", got)
	}
	if got := m.SearchTypeKeys(); !slices.Equal(got, []string{"event"}) {
		t.Errorf("types in public search = %v, want event: a result needs a page to link to", got)
	}
}

func TestFieldAccessors(t *testing.T) {
	speaker := event()
	speaker.Key, speaker.URLPattern = "speaker", ""
	m, err := model.New(speaker, event(
		model.Text("venue"),
		model.Number("seats"),
		model.Text("cost_center").AdminOnly(),
		model.References("speakers", "speaker"),
	))
	if err != nil {
		t.Fatal(err)
	}
	want := "// Generated by `sill model lock` from api/internal/model/types. Do not edit.\n" +
		`import type { ContentType } from "./cms";
import { fieldValue, type FieldSource } from "./entry-fields";

export const declaredFields = {
  event: (entry: FieldSource, typeDef: ContentType | undefined) => ({
    venue: fieldValue(entry, typeDef, "venue", "text"),
    seats: fieldValue(entry, typeDef, "seats", "number"),
    speakers: fieldValue(entry, typeDef, "speakers", "reference"),
  }),
};
`
	if got := string(m.FieldAccessors()); got != want {
		t.Errorf("accessors = %s\nwant %s", got, want)
	}

	m, err = model.New(event(model.Text("cost_center").AdminOnly()))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(m.FieldAccessors()); !strings.Contains(got, "declaredFields = {};") || strings.Contains(got, "import") {
		t.Errorf("accessors without public fields = %s, want an empty object", got)
	}
}

func TestNewRefusesAWrongDeclaration(t *testing.T) {
	yes := model.Option{Value: "yes", Label: "Yes"}
	with := func(change func(*model.Type)) []model.Type {
		typ := event()
		change(&typ)
		return []model.Type{typ}
	}
	field := func(f model.Field) []model.Type { return []model.Type{event(f)} }
	tests := []struct {
		name  string
		types []model.Type
		want  string
	}{
		{"reserved field key", field(model.Text("slug")), `type "event": field "slug": the key is reserved`},
		{"list column as a field key", field(model.Text("author")), `type "event": field "author": the key is reserved`},
		{"reserved type key", with(func(typ *model.Type) { typ.Key = "slug" }), `type "slug": the key is reserved`},
		{"upper case key", field(model.Text("startsOn")), `type "event": field "startsOn": the key must be ASCII snake_case`},
		{"key starting with a digit", field(model.Text("2nd")), `type "event": field "2nd": the key must be ASCII snake_case`},
		{"empty key", field(model.Text("")), `type "event": field "": the key must be ASCII snake_case`},
		{"64-character key", field(model.Text(strings.Repeat("a", 64))), "at most 63 characters"},
		{"field declared twice", []model.Type{event(model.Text("venue"), model.Number("venue"))}, `type "event": field "venue": declared twice`},
		{"type declared twice", []model.Type{event(), event()}, `type "event": declared twice`},
		{"unknown target", field(model.Reference("host", "person")), `type "event": field "host": target type "person" is not declared`},
		{"unknown target of a list", field(model.References("hosts", "person")), `type "event": field "hosts": target type "person" is not declared`},
		{"pattern outside RE2", field(model.Text("code").Pattern(`(?=x)`)), `type "event": field "code": pattern does not compile as RE2`},
		{"no plural", with(func(typ *model.Type) { typ.Plural = "" }), "label, singular and plural are all needed"},
		{"icon", with(func(typ *model.Type) { typ.Icon = "CalendarDays" }), `icon "CalendarDays"`},
		{"URL pattern without a slug", with(func(typ *model.Type) { typ.URLPattern = "/events" }), `URL pattern "/events"`},
		{"URL pattern to another host", with(func(typ *model.Type) { typ.URLPattern = "//evil.example/{slug}" }), "URL pattern"},
		{"shared URL pattern", append(with(func(typ *model.Type) { typ.Key = "talk" }), event()), `URL pattern "/events/{slug}" is already used by type "talk"`},
		{"URL pattern under api", with(func(typ *model.Type) { typ.URLPattern = "/api/{slug}" }), `type "event": URL pattern "/api/{slug}" uses a path the server owns`},
		{"URL pattern under the comment form", with(func(typ *model.Type) { typ.URLPattern = "/_comments/{slug}" }), `type "event": URL pattern "/_comments/{slug}" uses a path the server owns`},
		{"URL pattern under media", with(func(typ *model.Type) { typ.URLPattern = "/media/{slug}" }), "uses a path the server owns"},
		{"URL pattern under search", with(func(typ *model.Type) { typ.URLPattern = "/search/{slug}" }), "uses a path the server owns"},
		{"URL pattern under a taxonomy", with(func(typ *model.Type) { typ.URLPattern = "/category/{slug}" }), "uses a path the server owns"},
		{"URL pattern at the later pages of a list", append(with(func(typ *model.Type) { typ.Key, typ.URLPattern = "talk", "/events/page/{slug}" }), event()), `type "talk": URL pattern "/events/page/{slug}" is under /events/page/, where the list of type "event" has its later pages`},
		{"pages without a URL pattern", with(func(typ *model.Type) { typ.Key, typ.URLPattern = "page", "" }), `type "page": needs a URL pattern`},
		{"list at a later page of a list", append(with(func(typ *model.Type) { typ.Key, typ.URLPattern = "talk", "/events/page/2/{slug}" }), event()), `type "talk": URL pattern "/events/page/2/{slug}" is under /events/page/`},
		{"no list column", with(func(typ *model.Type) { typ.ListColumns = nil }), "at least one list column is needed"},
		{"unknown list column", with(func(typ *model.Type) { typ.ListColumns = []string{"venue"} }), `list column "venue" is neither`},
		{"list column twice", with(func(typ *model.Type) { typ.ListColumns = []string{"title", "title"} }), `list column "title" is listed twice`},
		{"empty label", field(model.Text("venue").Label(" ")), "the label is empty"},
		{"min over max", field(model.Number("seats").Min(5).Max(1)), "min 5 is greater than max 1"},
		{"infinite max", field(model.Number("seats").Max(math.Inf(1))), "min and max must be finite numbers"},
		{"min length over max length", field(model.Text("venue").MinLength(5).MaxLength(1)), "min length 5 is greater than max length 1"},
		{"negative min length", field(model.Text("venue").MinLength(-1)), "min length must not be negative"},
		{"zero max items", field(model.References("hosts", "event").MaxItems(0)), "max items must be at least 1"},
		{"no options", field(model.Select("size")), "at least one option is needed"},
		{"option without a label", field(model.Select("size", model.Option{Value: "s"})), "every option needs a value and a label"},
		{"option twice", field(model.Select("size", yes, yes)), `option "yes" is listed twice`},
		{"more items than options", field(model.Multiselect("sizes", yes).MinItems(2)), "min items 2 is more than the 1 options"},
		{"MIME type", field(model.Media("poster").AllowedMIMETypes("png")), `allowed MIME type "png"`},
		{"unique with a default", field(model.Text("venue").Unique().Default("Hall")), "a unique field cannot have a default"},
		{"default outside the options", field(model.Select("size", yes).Default("no")), `the default must be one of the options`},
		{"default item outside the options", field(model.Multiselect("sizes", yes).Default("no")), `the default has a value that is not one of the options`},
		{"too few default items", field(model.Multiselect("sizes", yes).MinItems(1).Default()), "the default must have at least 1 item"},
		{"default over max", field(model.Number("seats").Max(3).Default(4)), "the default must be at most 3"},
		{"default NaN", field(model.Number("seats").Default(math.NaN())), "the default must be a finite number"},
		{"default too long", field(model.Text("venue").MaxLength(3).Default("hall")), "the default must be at most 3 characters long"},
		{"default against the pattern", field(model.Text("venue").Pattern("^[a-z]+$").Default("Hall")), "the default does not match the pattern"},
		{"default date", field(model.Date("starts_on").Default("31/01/2027")), "the default must be a date"},
		{"default time", field(model.DateTime("doors_at").Default("2027-01-31")), "the default must be a time"},
		{"default URL", field(model.URL("website").Default("javascript:alert(1)")), "the default must be an absolute http or https URL"},
		{"default URL without a hostname", field(model.URL("website").Default("https://:443")), "the default must be an absolute http or https URL"},
		{"empty default of a required field", field(model.Text("venue").Required().Default(" ")), "the default is empty, but the field is required"},
		{"empty default list of a required field", field(model.Multiselect("sizes", yes).Required().Default()), "the default is empty, but the field is required"},
		{"default email", field(model.Email("contact").Default("Info <info@example.com>")), "the default must be an email address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := model.New(tt.types...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

// Entries at the root have no list page, so only a list's own pages are taken.
func TestNewAcceptsPatternsBesideAList(t *testing.T) {
	at := func(key, pattern string) model.Type {
		typ := event()
		typ.Key, typ.URLPattern = key, pattern
		return typ
	}
	if _, err := model.New(at("page", "/{slug}"), at("sheet", "/page/{slug}"), at("event", "/events/{slug}"),
		at("talk", "/events/talks/{slug}"), at("handout", "/events/pages/{slug}"), at("speaker", "")); err != nil {
		t.Errorf("patterns that share no address were refused: %v", err)
	}
}

func TestNewReportsEveryProblem(t *testing.T) {
	_, err := model.New(event(model.Text("slug"), model.Reference("host", "person")))
	if err == nil || !strings.Contains(err.Error(), `field "slug"`) || !strings.Contains(err.Error(), `field "host"`) {
		t.Fatalf("error = %v, want both fields named", err)
	}
}

func TestModelHashFollowsTheDeclaration(t *testing.T) {
	hash := func(typ model.Type) string {
		t.Helper()
		m, err := model.New(typ)
		if err != nil {
			t.Fatal(err)
		}
		return m.Manifest().ModelHash
	}
	before := hash(event(model.Text("venue").MaxLength(120)))
	if again := hash(event(model.Text("venue").MaxLength(120))); again != before {
		t.Errorf("hash of the same declaration = %s, want %s", again, before)
	}
	if after := hash(event(model.Text("venue").MaxLength(121))); after == before {
		t.Error("the hash did not change with max length")
	}
}

func TestEmptyDefaultListIsAnArray(t *testing.T) {
	m, err := model.New(event(model.Multiselect("sizes", model.Option{Value: "s", Label: "Small"}).Default()))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m.Manifest())
	if err != nil || !strings.Contains(string(raw), `"default":[]`) {
		t.Fatalf("manifest = %s, %v, want the default []", raw, err)
	}
}

func TestModelKeepsItsOwnCopyOfLists(t *testing.T) {
	options := []model.Option{{Value: "s", Label: "Small"}}
	defaults, types := []string{"s"}, []string{"image/*"}
	m, err := model.New(event(model.Multiselect("sizes", options...).Default(defaults...), model.Media("poster").AllowedMIMETypes(types...)))
	if err != nil {
		t.Fatal(err)
	}
	options[0].Label, defaults[0], types[0] = "Changed", "changed", "changed"
	raw, err := json.Marshal(m.Manifest())
	if err != nil || strings.Contains(strings.ToLower(string(raw)), "changed") {
		t.Fatalf("manifest = %s, %v, want it unchanged", raw, err)
	}
}

func TestEntryColumnNamesAreReserved(t *testing.T) {
	names := strings.Split(content.EntryCols, ", ")
	for _, name := range append(names, "fields") {
		if _, err := model.New(event(model.Text(name))); err == nil || !strings.Contains(err.Error(), "the key is reserved") {
			t.Errorf("field %q: error = %v, want it reserved", name, err)
		}
	}
}

// A name that becomes reserved needs a way out for a site that already uses it.
func TestAFieldCanBeRenamedFromAReservedKey(t *testing.T) {
	if _, err := model.New(event(model.Boolean("closed_for_comments").Was("comments_closed"))); err != nil {
		t.Errorf("rename a field from a key that is reserved now: %v", err)
	}
}

func TestBuiltInColumnsMatchTheEntryList(t *testing.T) {
	if want := append([]string{"title"}, entryviews.ColumnIDs...); !slices.Equal(model.BuiltInColumns, want) {
		t.Errorf("BuiltInColumns = %v, want %v", model.BuiltInColumns, want)
	}
}

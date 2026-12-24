package languages

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/testdb"
)

func newStore(t *testing.T) (*Store, *pgxpool.Pool, *testdb.Notifier) {
	t.Helper()
	pool := testdb.Open(t)
	testdb.RemoveLanguages(t, pool, "de", "fr", "he", "nl", "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "de", "fr", "he", "nl", "sv") })
	notifier := &testdb.Notifier{}
	return NewStore(pool, notifier), pool, notifier
}

func ptr[T any](v T) *T { return &v }

func insertPage(t *testing.T, pool *pgxpool.Pool, lang, slug string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES (gen_random_uuid(), 'page', $1, $2, gen_random_uuid(), 'Page')`, slug, lang); err != nil {
		t.Fatalf("insert page: %v", err)
	}
}

func wantField(t *testing.T, err error, field string) {
	t.Helper()
	var v ValidationError
	if !errors.As(err, &v) || v.Field != field {
		t.Errorf("err = %v, want validation error on %s", err, field)
	}
}

func TestCreateDefaultsAndListIncludesInactive(t *testing.T) {
	s, _, notifier := newStore(t)
	ctx := t.Context()

	de, err := s.Create(ctx, Input{Code: "de", Name: " Deutsch "})
	if err != nil {
		t.Fatal(err)
	}
	if de != (Language{Code: "de", Name: "Deutsch", URLPrefix: "de", Active: true, Direction: "ltr"}) {
		t.Fatalf("created %+v", de)
	}
	if !slices.Equal(notifier.Tags(), []string{"site"}) {
		t.Fatalf("notified %v, want site", notifier.Tags())
	}
	notifier.Reset()
	if _, err := s.Create(ctx, Input{Code: "he", Name: "עברית", Direction: "rtl", Active: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("inactive language notified %v", notifier.Calls())
	}

	list, err := s.List(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Other packages' tests leave their own languages behind.
	byCode := map[string]Language{}
	for _, l := range list {
		byCode[l.Code] = l
	}
	if list[0].Code != "en" || list[0].Name != "English" || !byCode["de"].Active || byCode["he"].Active || byCode["he"].Direction != "rtl" {
		t.Fatalf("list = %+v", list)
	}
	if page, err := s.List(ctx, 1, 0); err != nil || len(page) != 1 || page[0].Code != "en" {
		t.Fatalf("List(1, 0) = %+v, %v", page, err)
	}
}

func TestCreateRejectsUnsafeLanguages(t *testing.T) {
	s, pool, _ := newStore(t)
	ctx := t.Context()
	if _, err := s.Create(ctx, Input{Code: "de", Name: "Deutsch"}); err != nil {
		t.Fatal(err)
	}
	insertPage(t, pool, "en", "fr")
	insertPage(t, pool, "en", "nl")
	if _, err := pool.Exec(ctx, `UPDATE entries SET status = 'trash' WHERE slug = 'nl'`); err != nil {
		t.Fatal(err)
	}
	insertPage(t, pool, "en", "about")
	if _, err := pool.Exec(ctx, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title)
		SELECT id, type, 'sv', lang, title FROM entries WHERE slug = 'about'`); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		in    Input
		field string
	}{
		{Input{Code: "DE", Name: "x"}, "code"},
		{Input{Code: "../x", Name: "x"}, "code"},
		{Input{Code: "it", Name: " "}, "name"},
		{Input{Code: "it", Name: "Italiano", Direction: "ttb"}, "direction"},
		{Input{Code: "it", Name: "Italiano", URLPrefix: ptr("")}, "url_prefix"},
		{Input{Code: "it", Name: "Italiano", URLPrefix: ptr("it/x")}, "url_prefix"},
		{Input{Code: "it", Name: "Italiano", URLPrefix: ptr("api")}, "url_prefix"},
		{Input{Code: "de-AT", Name: "Österreich", URLPrefix: ptr("de")}, "url_prefix"},
		{Input{Code: "it", Name: "Italiano", URLPrefix: ptr("tag")}, "url_prefix"},
		{Input{Code: "it", Name: "Italiano", URLPrefix: ptr("blog")}, "url_prefix"},
		{Input{Code: "fr", Name: "Français"}, "url_prefix"},
		{Input{Code: "nl", Name: "Nederlands"}, "url_prefix"},
		{Input{Code: "sv", Name: "Svenska"}, "url_prefix"},
	} {
		_, err := s.Create(ctx, tc.in)
		wantField(t, err, tc.field)
	}
	if _, err := s.Create(ctx, Input{Code: "fr", Name: "Français", Active: ptr(false)}); err != nil {
		t.Fatalf("an inactive language may share a page's address until it is switched on: %v", err)
	}
	if _, err := s.Update(ctx, "fr", Update{Active: ptr(true)}); err == nil {
		t.Fatal("activating fr while /fr/ is a page succeeded")
	}
	if _, err := s.Create(ctx, Input{Code: "de", Name: "Deutsch"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate code err = %v, want ErrConflict", err)
	}
}

func TestUpdateProtectsTheDefaultLanguage(t *testing.T) {
	s, _, _ := newStore(t)
	ctx := t.Context()

	_, err := s.Update(ctx, "en", Update{Active: ptr(false)})
	wantField(t, err, "active")
	_, err = s.Update(ctx, "en", Update{IsDefault: ptr(false)})
	wantField(t, err, "is_default")
	_, err = s.Update(ctx, "en", Update{URLPrefix: ptr("en")})
	wantField(t, err, "url_prefix")
	if _, err := s.Update(ctx, "xx", Update{Name: ptr("x")}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown code err = %v, want ErrNotFound", err)
	}

	en, err := s.Update(ctx, "en", Update{Name: ptr("English (US)"), Direction: ptr("ltr")})
	if err != nil || en.Name != "English (US)" || !en.IsDefault || en.URLPrefix != "" {
		t.Fatalf("rename default = %+v, %v", en, err)
	}
}

func TestUpdateMovesTheDefaultLanguage(t *testing.T) {
	s, pool, notifier := newStore(t)
	ctx := t.Context()
	if _, err := s.Create(ctx, Input{Code: "de", Name: "Deutsch", Active: ptr(false)}); err != nil {
		t.Fatal(err)
	}

	_, err := s.Update(ctx, "de", Update{IsDefault: ptr(true)})
	wantField(t, err, "active")

	insertPage(t, pool, "de", "en")
	_, err = s.Update(ctx, "de", Update{IsDefault: ptr(true), Active: ptr(true)})
	wantField(t, err, "url_prefix")
	if list, _ := s.List(ctx, 100, 0); list[0].Code != "en" || list[0].URLPrefix != "" {
		t.Fatalf("rejected move changed languages: %+v", list)
	}
	if _, err := s.Create(ctx, Input{Code: "fr", Name: "Français"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE entries SET slug = 'fr' WHERE lang = 'de'`); err != nil {
		t.Fatal(err)
	}
	_, err = s.Update(ctx, "de", Update{IsDefault: ptr(true), Active: ptr(true)})
	wantField(t, err, "url_prefix")
	if _, err := pool.Exec(ctx, `UPDATE entries SET slug = 'about' WHERE lang = 'de'`); err != nil {
		t.Fatal(err)
	}

	notifier.Reset()
	de, err := s.Update(ctx, "de", Update{IsDefault: ptr(true), Active: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if !de.IsDefault || !de.Active || de.URLPrefix != "" {
		t.Fatalf("new default = %+v", de)
	}
	list, err := s.List(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Code != "de" || !slices.Contains(list, Language{Code: "en", Name: "English", URLPrefix: "en", Active: true, Direction: "ltr"}) {
		t.Fatalf("after move = %+v", list)
	}
	if !slices.Equal(notifier.Tags(), []string{"site"}) {
		t.Fatalf("notified %v, want site", notifier.Tags())
	}
}

func TestDefaultMoveNeverGivesAReservedPrefix(t *testing.T) {
	s, pool, _ := newStore(t)
	ctx := t.Context()
	testdb.RemoveLanguages(t, pool, "tag", "mcp")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "tag", "mcp") })

	if _, err := s.Create(ctx, Input{Code: "tag", Name: "Example", URLPrefix: ptr("tg")}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Update(ctx, "tag", Update{IsDefault: ptr(true)})
	wantField(t, err, "is_default")

	// A default set before these checks existed.
	for _, q := range []string{
		`INSERT INTO languages (code, name, url_prefix) VALUES ('mcp', 'Legacy', 'mc')`,
		`UPDATE languages SET is_default = false WHERE code = 'en'`,
		`UPDATE languages SET is_default = true, url_prefix = '' WHERE code = 'mcp'`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.Update(ctx, "en", Update{IsDefault: ptr(true)})
	wantField(t, err, "is_default")
	if list, _ := s.List(ctx, 100, 0); list[0].Code != "mcp" {
		t.Fatalf("rejected move changed the default: %+v", list[0])
	}
}

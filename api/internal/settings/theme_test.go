package settings

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

type themeValues = map[string]map[string]string

func putTheTheme(t *testing.T, store *Store, theme *ThemeSettings) Settings {
	t.Helper()
	got, err := store.Put(t.Context(), uuid.Nil, Input{Theme: theme})
	if err != nil {
		t.Fatalf("put %+v: %v", theme, err)
	}
	return got
}

func publicThemeJSON(t *testing.T, store *Store) string {
	t.Helper()
	pub, err := store.Public(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(pub.Theme)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestThemeIsNotSetUntilOneIsChosen(t *testing.T) {
	store := NewStore(testdb.Open(t), &testdb.Notifier{})
	if got := publicThemeJSON(t, store); got != "null" {
		t.Fatalf("public theme with no settings row = %s, want none", got)
	}
	got := putTheTheme(t, store, nil)
	if got.Theme.Key != nil || len(got.Theme.Options) != 0 {
		t.Fatalf("theme = %+v, want none chosen", got.Theme)
	}
	// Options alone choose nothing: SITE_THEME still decides.
	putTheTheme(t, store, &ThemeSettings{Options: themeValues{"starter": {"accent": "#0057b8"}}})
	if got := publicThemeJSON(t, store); got != "null" {
		t.Fatalf("public theme with options only = %s, want none", got)
	}
}

func TestThemeOptionsAreKeptPerTheme(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	logo := insertMedia(t, pool, "image/png", "live")
	if _, err := pool.Exec(t.Context(), `UPDATE media SET width = 300, height = 80, sha256 = '0123456789abcdef' WHERE id = $1`, logo); err != nil {
		t.Fatal(err)
	}

	business := map[string]string{"accent": "#0057b8", "logo": logo.String(), "opening_hours": "Mon to Fri\n9 to 17"}
	got := putTheTheme(t, store, &ThemeSettings{Key: new("business"), Options: themeValues{
		"business": {"accent": " #0057B8 ", "logo": logo.String(), "opening_hours": "Mon to Fri\r\n9 to 17\n"},
	}})
	if got.Theme.Key == nil || *got.Theme.Key != "business" || !reflect.DeepEqual(got.Theme.Options, themeValues{"business": business}) {
		t.Fatalf("theme = %+v, want business with %v", got.Theme, business)
	}
	if calls := notify.Calls(); len(calls) != 1 || !reflect.DeepEqual(calls[0], []string{"site"}) {
		t.Fatalf("notified tags = %v, want one purge of every page", calls)
	}
	want := `{"key":"business","options":{"accent":"#0057b8","logo":{"height":80,"url":"/media/` + logo.String() + `.png","version":"01234567","width":300},"opening_hours":"Mon to Fri\n9 to 17"}}`
	if got := publicThemeJSON(t, store); got != want {
		t.Fatalf("public theme = %s\nwant %s", got, want)
	}

	// Another theme starts with its own options, and none of the first one's.
	got = putTheTheme(t, store, &ThemeSettings{Key: new("starter"), Options: themeValues{"starter": {"accent": "#9b1c1c"}}})
	if want := (themeValues{"business": business, "starter": {"accent": "#9b1c1c"}}); !reflect.DeepEqual(got.Theme.Options, want) {
		t.Fatalf("options = %v, want %v", got.Theme.Options, want)
	}
	if got := publicThemeJSON(t, store); got != `{"key":"starter","options":{"accent":"#9b1c1c"}}` {
		t.Fatalf("public theme = %s", got)
	}

	// Switching back needs no options, and a save that leaves the theme out keeps it.
	putTheTheme(t, store, &ThemeSettings{Key: new("business")})
	putTheTheme(t, store, nil)
	if got := publicThemeJSON(t, store); got != want {
		t.Fatalf("public theme after switching back = %s\nwant %s", got, want)
	}

	// Options that are sent replace the theme's, so an empty one is cleared.
	got = putTheTheme(t, store, &ThemeSettings{Options: themeValues{"business": {"accent": "", "opening_hours": "Closed"}}})
	if want := (themeValues{"business": {"opening_hours": "Closed"}, "starter": {"accent": "#9b1c1c"}}); got.Theme.Key != nil || !reflect.DeepEqual(got.Theme.Options, want) {
		t.Fatalf("theme = %+v, want none chosen and options %v", got.Theme, want)
	}
}

func TestThemeRefusesWhatTheCodeDoesNotDeclare(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	putTheTheme(t, store, &ThemeSettings{Key: new("starter"), Options: themeValues{"starter": {"accent": "#0057b8"}}})
	notify.Reset()

	for name, test := range map[string]struct {
		in    ThemeSettings
		field string
		msg   string
	}{
		"unknown theme":             {ThemeSettings{Key: new("gone")}, "theme.key", `no theme "gone"`},
		"empty theme":               {ThemeSettings{Key: new("")}, "theme.key", "no theme"},
		"options of an unknown":     {ThemeSettings{Options: themeValues{"gone": {}}}, "theme.options", `no theme "gone"`},
		"option of another theme":   {ThemeSettings{Options: themeValues{"starter": {"opening_hours": "x"}}}, "theme.options.starter.opening_hours", "no option"},
		"not a colour":              {ThemeSettings{Options: themeValues{"starter": {"accent": "red"}}}, "theme.options.starter.accent", "hex colour"},
		"colour that can't be read": {ThemeSettings{Options: themeValues{"starter": {"accent": "#ffdd00"}}}, "theme.options.starter.accent", "at least 4.5 to 1"},
		"long text":                 {ThemeSettings{Options: themeValues{"business": {"opening_hours": strings.Repeat("ש", 301)}}}, "theme.options.business.opening_hours", "at most 300"},
		"no image id":               {ThemeSettings{Options: themeValues{"starter": {"logo": "/x.png"}}}, "theme.options.starter.logo", "media library"},
		"unknown image":             {ThemeSettings{Options: themeValues{"starter": {"logo": uuid.NewString()}}}, "theme.options.starter.logo", "media library"},
		"pdf":                       {ThemeSettings{Options: themeValues{"starter": {"logo": insertMedia(t, pool, "application/pdf", "live").String()}}}, "theme.options.starter.logo", "media library"},
		"pending image":             {ThemeSettings{Options: themeValues{"starter": {"logo": insertMedia(t, pool, "image/png", "pending").String()}}}, "theme.options.starter.logo", "media library"},
	} {
		_, err := store.Put(t.Context(), uuid.Nil, Input{Theme: &test.in})
		var v ValidationError
		if !errors.As(err, &v) || v.Field != test.field || !strings.Contains(v.Msg, test.msg) {
			t.Errorf("%s: put = %v (field %q), want %q on %s", name, err, v.Field, test.msg, test.field)
		}
	}
	if got := publicThemeJSON(t, store); got != `{"key":"starter","options":{"accent":"#0057b8"}}` {
		t.Errorf("public theme after refused saves = %s, want the saved one", got)
	}
	if calls := notify.Calls(); len(calls) != 0 {
		t.Errorf("refused saves notified %v", calls)
	}
}

func TestThemeSaveRollsBackWithItsPurge(t *testing.T) {
	pool := testdb.Open(t)
	refused := errors.New("no deploy")
	store := NewStore(pool, deploy.NotifierFunc(func(context.Context, pgx.Tx, []string) error { return refused }))
	if _, err := store.Put(t.Context(), uuid.Nil, Input{Theme: &ThemeSettings{Key: new("business"), Options: themeValues{"business": {"accent": "#0057b8"}}}}); !errors.Is(err, refused) {
		t.Fatalf("put = %v, want the notifier's error", err)
	}
	var options int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM theme_options`).Scan(&options); err != nil || options != 0 {
		t.Fatalf("stored options = %d, %v; want none", options, err)
	}
}

func removedTheme(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE site_settings SET theme = 'gone'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO theme_options (theme, option, value) VALUES ('gone', 'accent', '#111111')`); err != nil {
		t.Fatal(err)
	}
}

func TestRemovedThemeFallsBackToStarterAndLogsOnce(t *testing.T) {
	pool := testdb.Open(t)
	logs := captureLogs(t)
	store := NewStore(pool, &testdb.Notifier{})
	putTheTheme(t, store, &ThemeSettings{Key: new("business"), Options: themeValues{"starter": {"accent": "#0057b8"}}})
	removedTheme(t, pool)

	for range 2 {
		if got := publicThemeJSON(t, store); got != `{"key":"starter","options":{"accent":"#0057b8"}}` {
			t.Fatalf("public theme = %s, want starter with its own options", got)
		}
	}
	if n := strings.Count(logs.String(), "event=settings.theme_missing"); n != 1 || !strings.Contains(logs.String(), "theme=gone") {
		t.Fatalf("logged %d times, want once with the theme's key:\n%s", n, logs)
	}

	// The admin still sees the stored choice, so it can say what happened, and a
	// client may save the settings as it read them.
	got, err := store.Get(t.Context())
	if err != nil || got.Theme.Key == nil || *got.Theme.Key != "gone" {
		t.Fatalf("theme = %+v, %v; want the stored key", got.Theme, err)
	}
	if got := putTheTheme(t, store, &got.Theme); *got.Theme.Key != "gone" {
		t.Fatalf("theme = %+v, want the stored key kept", got.Theme)
	}
}

func TestDeletedLogoLeavesTheTheme(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
	logo := insertMedia(t, pool, "image/png", "live")
	putTheTheme(t, store, &ThemeSettings{Key: new("starter"), Options: themeValues{"starter": {"logo": logo.String(), "accent": "#0057b8"}}})
	if _, err := pool.Exec(t.Context(), `DELETE FROM media WHERE id = $1`, logo); err != nil {
		t.Fatal(err)
	}
	if got := publicThemeJSON(t, store); got != `{"key":"starter","options":{"accent":"#0057b8"}}` {
		t.Fatalf("public theme after deleting the logo = %s", got)
	}
}

// The delete of a file locks it and then the options that name it. A save of the
// same options at that moment has to take them in the same order.
func TestThemeSaveWaitsForTheDeleteOfItsLogo(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool, &testdb.Notifier{})
	logo := insertMedia(t, pool, "image/png", "live")
	putTheTheme(t, store, &ThemeSettings{Key: new("business"), Options: themeValues{"business": {"logo": logo.String()}}})

	deletion, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = deletion.Rollback(t.Context()) }()
	var pid int
	if err := deletion.QueryRow(t.Context(), `SELECT pg_backend_pid() FROM media WHERE id = $1 FOR UPDATE`, logo).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := store.Put(t.Context(), uuid.Nil, Input{Theme: &ThemeSettings{Key: new("business"), Options: themeValues{"business": {"logo": logo.String(), "accent": "#9b1c1c"}}}})
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the save did not wait for the delete within 10 seconds")
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND $1::int = ANY (pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := deletion.Exec(t.Context(), `DELETE FROM media WHERE id = $1`, logo); err != nil {
		t.Fatalf("delete the logo during a save: %v", err)
	}
	if err := deletion.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.As(err, new(ValidationError)) {
		t.Errorf("save with a logo that is gone = %v, want a refusal of the logo", err)
	}
}

func TestPreviewThemeSavesNothing(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	store := NewStore(pool, notify)
	logo := insertMedia(t, pool, "image/png", "live")

	got, err := store.PreviewTheme(t.Context(), "business", map[string]string{"accent": "#0057B8", "logo": logo.String(), "opening_hours": ""})
	if err != nil {
		t.Fatal(err)
	}
	want := PublicTheme{Key: "business", Options: map[string]any{"accent": "#0057b8", "logo": ThemeImage{URL: "/media/" + logo.String() + ".png", Version: "x"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("preview = %+v, want %+v", got, want)
	}
	if got := publicThemeJSON(t, store); got != "null" || len(notify.Calls()) != 0 {
		t.Fatalf("after a preview the public theme is %s and %v was purged, want no change", got, notify.Calls())
	}
	var v ValidationError
	if _, err := store.PreviewTheme(t.Context(), "business", map[string]string{"accent": "#ffdd00"}); !errors.As(err, &v) || v.Field != "theme.options.business.accent" {
		t.Fatalf("preview of an unreadable colour = %v, want a validation error on it", err)
	}
	if _, err := store.PreviewTheme(t.Context(), "gone", nil); !errors.As(err, &v) || v.Field != "theme.key" {
		t.Fatalf("preview of an unknown theme = %v, want a validation error on theme.key", err)
	}
}

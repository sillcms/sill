package media

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

func (f replaceFixture) useAsLogo(t *testing.T, id uuid.UUID, theme string) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO theme_options (theme, option, media_id) VALUES ($1, 'logo', $2)`, theme, id); err != nil {
		t.Fatal(err)
	}
}

func TestLogoOfAThemeCountsAsAUse(t *testing.T) {
	f := newReplaceFixture(t, nil)
	logo := f.upload(t, "logo.png", pngOf(t, 40, 10, 10))
	onlyLogo := f.upload(t, "only-logo.png", pngOf(t, 40, 10, 30))
	other := f.upload(t, "other.png", pngOf(t, 40, 10, 20))
	f.useAsLogo(t, onlyLogo.ID, "starter")
	f.useAsLogo(t, logo.ID, "business")
	f.useAsLogo(t, logo.ID, "gone")
	// The same file in an entry: the count adds both kinds of use.
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO entries (id,type,slug,lang,translation_group,status,title,body,seo)
		VALUES ($1,'post','logo-in-a-post',(SELECT code FROM languages WHERE is_default),$2,'draft','Logo','[{"_type":"image","src":"`+logo.URL+`","alt":""}]','{}')`,
		uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}

	list, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[uuid.UUID]int{}
	for _, item := range list.Items {
		counts[item.ID] = item.UseCount
	}
	if counts[logo.ID] != 3 || counts[onlyLogo.ID] != 1 || counts[other.ID] != 0 {
		t.Errorf("use counts = %v, want 3 for %s, 1 for %s and 0 for %s", counts, logo.ID, onlyLogo.ID, other.ID)
	}
	unused, err := f.store.ListPage(t.Context(), ListFilter{Limit: 10, Unused: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unused.Items) != 1 || unused.Items[0].ID != other.ID {
		t.Errorf("unused files = %+v, want only %s", unused.Items, other.ID)
	}

	// The theme uses are named for everyone who may open the file, by the names
	// the admin shows; a theme that left the code has only its keys.
	usage, err := f.store.Usage(t.Context(), logo.ID, &auth.User{ID: uuid.New(), Role: auth.RoleAuthor})
	if err != nil {
		t.Fatal(err)
	}
	if want := []ThemeUse{{"Business", "Logo"}, {"gone", "logo"}}; !slices.Equal(usage.Themes, want) {
		t.Errorf("theme uses = %+v, want %+v", usage.Themes, want)
	}
	if usage, err = f.store.Usage(t.Context(), other.ID, f.owner); err != nil || usage.Themes == nil || len(usage.Themes) != 0 {
		t.Errorf("theme uses of an unused file = %+v, %v; want an empty list", usage.Themes, err)
	}
}

func TestChangingALogoPurgesEveryPage(t *testing.T) {
	f := newReplaceFixture(t, nil)
	logo := f.upload(t, "logo.png", pngOf(t, 40, 10, 10))
	f.useAsLogo(t, logo.ID, "business")

	if _, err := f.store.replaceNow(t.Context(), logo.ID, bytes.NewReader(pngOf(t, 60, 10, 200)), 10<<20, f.owner); err != nil {
		t.Fatal(err)
	}
	calls := f.notify.Calls()
	if len(calls) == 0 {
		t.Fatal("the replace published no purge")
	}
	for _, call := range calls {
		if !slices.Contains(call, "site") {
			t.Errorf("a purge of the replace has tags %v, want site too: every page shows the logo", call)
		}
	}

	f.notify.Reset()
	if _, err := f.store.Delete(t.Context(), logo.ID, f.owner); err != nil {
		t.Fatal(err)
	}
	if calls := f.notify.Calls(); len(calls) != 1 || !slices.Contains(calls[0], "site") {
		t.Errorf("purges of the delete = %v, want one with site", calls)
	}
	var left int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM theme_options`).Scan(&left); err != nil || left != 0 {
		t.Errorf("theme options after the delete = %d, %v; want the logo cleared", left, err)
	}
}

// The save of a theme holds the file until it commits. The delete waits for it and
// has to see the logo that the save brought.
func TestDeletingAFileThatIsBecomingALogoPurgesEveryPage(t *testing.T) {
	f := newReplaceFixture(t, nil)
	logo := f.upload(t, "logo.png", pngOf(t, 40, 10, 10))
	save, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = save.Rollback(t.Context()) }()
	var pid int
	if err := save.QueryRow(t.Context(), `SELECT pg_backend_pid() FROM media WHERE id = $1 FOR SHARE`, logo.ID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err := save.Exec(t.Context(), `INSERT INTO theme_options (theme, option, media_id) VALUES ('business', 'logo', $1)`, logo.ID); err != nil {
		t.Fatal(err)
	}
	f.notify.Reset()
	deleted := make(chan error, 1)
	go func() {
		_, err := f.store.Delete(t.Context(), logo.ID, f.owner)
		deleted <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the delete did not wait for the save within 10 seconds")
		}
		if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND $1::int = ANY (pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-deleted:
			t.Fatalf("the delete ended before the save: %v", err)
		default:
		}
	}
	if err := save.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if calls := f.notify.Calls(); len(calls) != 1 || !slices.Contains(calls[0], "site") {
		t.Errorf("purges of the delete = %v, want one with site", calls)
	}
}

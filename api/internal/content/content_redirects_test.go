package content

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/model"
	"gocms/api/internal/testdb"
)

var (
	migrateOnce sync.Once
	migrateErr  error
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(ctx, pool) })
	if migrateErr != nil {
		pool.Close()
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	t.Cleanup(pool.Close)
	return pool
}

func token() string { return strings.ReplaceAll(uuid.NewString(), "-", "")[:16] }

func TestPublishedSlugUpdateCreatesRedirect(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	contentStore := NewStore(pool, notify)
	oldSlug := "old-" + token()
	newSlug := "new-" + token()

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "post", Slug: oldSlug, Lang: "en", Title: "Redirect test",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	entry, err = contentStore.SetStatus(context.Background(), entry.ID, "published")
	if err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	updated, err := contentStore.updateLive(context.Background(), entry.ID, Input{
		Type: "post", Slug: newSlug, Lang: "en", Title: "Redirect test",
	}, nil)
	if err != nil {
		t.Fatalf("update entry: %v", err)
	}
	if updated.Slug != newSlug {
		t.Fatalf("updated slug = %q, want %q", updated.Slug, newSlug)
	}

	var target string
	var status int
	err = pool.QueryRow(context.Background(), `SELECT target, status FROM redirects WHERE source_path = $1`,
		"/blog/"+oldSlug+"/").Scan(&target, &status)
	if err != nil {
		t.Fatalf("automatic redirect missing: %v", err)
	}
	if target != "/blog/"+newSlug+"/" || status != 301 {
		t.Fatalf("automatic redirect = target %q status %d, want /blog/%s/ 301", target, status, newSlug)
	}
	if len(notify.Calls()) != 2 {
		t.Fatalf("notifier calls = %d, want publish and update notifications", len(notify.Calls()))
	}
	for _, want := range []string{
		"entry:" + entry.ID.String(),
		"group:" + entry.TranslationGroup.String(),
		"list:post:en",
		"lang:en",
	} {
		if !hasTag(notify.Calls()[0], want) {
			t.Fatalf("publish tags %#v missing %q", notify.Calls()[0], want)
		}
		if !hasTag(notify.Calls()[1], want) {
			t.Fatalf("update tags %#v missing %q", notify.Calls()[1], want)
		}
	}
	if hasTag(notify.Calls()[0], "redirects") {
		t.Fatalf("publish tags %#v include redirects before the entry moved", notify.Calls()[0])
	}
	if !hasTag(notify.Calls()[1], "redirects") {
		t.Fatalf("update tags %#v missing redirects after the entry moved", notify.Calls()[1])
	}
}

func testPathModel(t *testing.T) *model.Model {
	t.Helper()
	declare := func(key, pattern string) model.Type {
		return model.Type{
			Key: key, Label: key, Singular: key, Plural: key + "s", Icon: "box",
			URLPattern: pattern, ListColumns: []string{"title"},
		}
	}
	m, err := model.New(declare("post", "/blog/{slug}"), declare("page", "/{slug}"), declare("event", "/events/{slug}"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestPublishedCustomTypeSlugUpdateCreatesRedirectAtURLPattern(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	contentStore := NewStore(pool, notify).WithModel(testPathModel(t))
	oldSlug := "old-event-" + token()
	newSlug := "new-event-" + token()

	entry, err := createAs(t, contentStore, pool, Input{Type: "event", Slug: oldSlug, Lang: "en", Title: "Event redirect test"})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	entry, err = contentStore.SetStatus(context.Background(), entry.ID, "published")
	if err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if _, err := contentStore.updateLive(context.Background(), entry.ID, Input{
		Type: "event", Slug: newSlug, Lang: "en", Title: "Event redirect test",
	}, nil); err != nil {
		t.Fatalf("update entry: %v", err)
	}

	var target string
	var status int
	err = pool.QueryRow(context.Background(), `SELECT target, status FROM redirects WHERE source_path = $1`,
		"/events/"+oldSlug+"/").Scan(&target, &status)
	if err != nil {
		t.Fatalf("automatic redirect missing: %v", err)
	}
	if target != "/events/"+newSlug+"/" || status != 301 {
		t.Fatalf("automatic redirect = target %q status %d, want /events/%s/ 301", target, status, newSlug)
	}
}

func TestCreateRefusesAContentTypeListPath(t *testing.T) {
	pool := testPool(t)
	contentStore := NewStore(pool, &testdb.Notifier{}).WithModel(testPathModel(t))
	_, err := createAs(t, contentStore, pool, Input{Type: "page", Slug: "events", Lang: "en", Title: "Events"})
	var ve ValidationError
	if !errors.As(err, &ve) || ve.Field != "slug" {
		t.Fatalf("create at the event list path error = %#v, want a slug ValidationError", err)
	}
}

func TestPublishedTitleUpdateRefreshesListButNotNavigation(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	contentStore := NewStore(pool, notify)
	slug := "body-update-" + token()

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "post", Slug: slug, Lang: "en", Title: "Before",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	if _, err := contentStore.SetStatus(context.Background(), entry.ID, "published"); err != nil {
		t.Fatalf("publish entry: %v", err)
	}
	if _, err := contentStore.updateLive(context.Background(), entry.ID, Input{
		Type: "post", Slug: slug, Lang: "en", Title: "After",
	}, nil); err != nil {
		t.Fatalf("update entry: %v", err)
	}
	if len(notify.Calls()) != 2 {
		t.Fatalf("notifier calls = %d, want 2", len(notify.Calls()))
	}
	last := notify.Calls()[len(notify.Calls())-1]
	for _, want := range []string{"entry:" + entry.ID.String(), "group:" + entry.TranslationGroup.String(), "list:post:en"} {
		if !hasTag(last, want) {
			t.Fatalf("body update tags %#v missing %q", last, want)
		}
	}
	for _, unwanted := range []string{"lang:en"} {
		if hasTag(last, unwanted) {
			t.Fatalf("body update tags %#v include navigation tag %q although the URL/status did not change", last, unwanted)
		}
	}
}

func TestDraftSlugUpdateCreatesNoRedirect(t *testing.T) {
	pool := testPool(t)
	notify := &testdb.Notifier{}
	contentStore := NewStore(pool, notify)
	oldSlug := "draft-old-" + token()
	newSlug := "draft-new-" + token()

	entry, err := createAs(t, contentStore, pool, Input{
		Type: "page", Slug: oldSlug, Lang: "en", Title: "Draft redirect test",
	})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	if _, err := contentStore.Update(context.Background(), entry.ID, Input{
		Type: "page", Slug: newSlug, Lang: "en", Title: "Draft redirect test",
	}, nil); err != nil {
		t.Fatalf("update entry: %v", err)
	}
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM redirects WHERE source_path = $1`,
		"/"+oldSlug+"/").Scan(&count); err != nil {
		t.Fatalf("count redirects: %v", err)
	}
	if count != 0 {
		t.Fatalf("draft move created %d redirects, want 0", count)
	}
}

func TestCreateTranslationGroupPermissionRule(t *testing.T) {
	pool := testPool(t)
	store := NewStore(pool, &testdb.Notifier{})
	ctx := context.Background()
	for _, lang := range []string{"de", "fr"} {
		if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ($1, $1) ON CONFLICT (code) DO NOTHING`, lang); err != nil {
			t.Fatalf("ensure language %s: %v", lang, err)
		}
	}
	newUser := func(role auth.Role) auth.User {
		t.Helper()
		u := auth.User{ID: uuid.New(), Role: role}
		if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Test', $3)`,
			u.ID, u.ID.String()+"@example.test", string(role)); err != nil {
			t.Fatalf("create %s: %v", role, err)
		}
		return u
	}
	owner := newUser(auth.RoleAuthor)
	other := newUser(auth.RoleAuthor)
	editor := newUser(auth.RoleEditor)

	source, err := store.Create(ctx, Input{
		Type: "page", Slug: "group-source-" + token(), Lang: "en", Title: "Source",
	}, &owner)
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	group := source.TranslationGroup

	missing := uuid.New()
	_, err = store.Create(ctx, Input{
		Type: "page", Slug: "group-missing-" + token(), Lang: "de", Title: "Missing", TranslationGroup: &missing,
	}, &owner)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("missing translation_group error = %v, want ValidationError", err)
	}

	_, err = store.Create(ctx, Input{
		Type: "page", Slug: "group-other-" + token(), Lang: "de", Title: "Other", TranslationGroup: &group,
	}, &other)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("other author error = %v, want ErrForbidden", err)
	}

	ownerTranslation, err := store.Create(ctx, Input{
		Type: "page", Slug: "group-owner-" + token(), Lang: "de", Title: "Owner", TranslationGroup: &group,
	}, &owner)
	if err != nil {
		t.Fatalf("owner may attach a translation to their own draft: %v", err)
	}
	if ownerTranslation.TranslationGroup != group {
		t.Fatalf("owner translation group = %s, want %s", ownerTranslation.TranslationGroup, group)
	}

	editorTranslation, err := store.Create(ctx, Input{
		Type: "page", Slug: "group-editor-" + token(), Lang: "fr", Title: "Editor", TranslationGroup: &group,
	}, &editor)
	if err != nil {
		t.Fatalf("editor may attach a translation to any entry: %v", err)
	}
	if editorTranslation.TranslationGroup != group {
		t.Fatalf("editor translation group = %s, want %s", editorTranslation.TranslationGroup, group)
	}
}

func createAs(t *testing.T, store *Store, pool *pgxpool.Pool, in Input) (Entry, error) {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(context.Background(), `INSERT INTO users (id, email, name, role) VALUES ($1, $2, 'Test', 'editor')`,
		id, id.String()+"@example.test"); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return store.Create(context.Background(), in, &auth.User{ID: id, Role: auth.RoleEditor})
}

func hasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

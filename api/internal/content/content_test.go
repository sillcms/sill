package content_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func listPublished(t *testing.T, store *content.Store, lang, typ string) []content.Entry {
	t.Helper()
	entries, _, err := store.ListPublishedKeyset(t.Context(), lang, typ, 100, 0, nil, content.Fallback{})
	if err != nil {
		t.Fatalf("ListPublishedKeyset: %v", err)
	}
	return entries
}

func validInput(slug, lang string) content.Input {
	return content.Input{
		Type:  "post",
		Slug:  slug,
		Lang:  lang,
		Title: "Hello",
		Body:  json.RawMessage(`[{"_type":"block","children":[{"_type":"span","text":"Hello"}]}]`),
		SEO:   json.RawMessage(`{"title":"Hello"}`),
	}
}

func bodyWithImage(fields string) json.RawMessage {
	return json.RawMessage(`[{"_type":"block"},{"_type":"block"},{"_type":"image",` + fields + `}]`)
}

func TestDeleteTakesTheCommentModerationLockBeforeEntryRows(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	entry, err := store.Create(ctx, validInput("delete-comment-lock", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	moderation, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = moderation.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := moderation.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('comment_moderation'))`); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := store.Delete(ctx, entry.ID, nil)
		deleted <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delete did not wait for the comment moderation lock")
		}
	}
	// While delete waits for the moderation lock it must hold no entry row lock:
	// moderation can still finish with the rows it needs, and the two cannot deadlock.
	if _, err := moderation.Exec(ctx, `SELECT id FROM entries WHERE id = $1 FOR UPDATE`, entry.ID); err != nil {
		t.Fatalf("the waiting delete holds the entry row: %v", err)
	}
	if err := moderation.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("delete after moderation finished: %v", err)
	}
}

func TestCreateRefusesMissingAuthor(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})

	_, err := store.Create(t.Context(), validInput("missing-author", "en"), nil)
	if !errors.Is(err, content.ErrForbidden) {
		t.Fatalf("create without author error = %v, want ErrForbidden", err)
	}
}

func TestCreateUpdateStatusDelete(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	ctx := t.Context()

	created, err := store.Create(ctx, validInput("hello-world", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == uuid.Nil {
		t.Fatal("create returned a nil id")
	}
	if created.Status != "draft" {
		t.Fatalf("create status = %q, want draft", created.Status)
	}
	if created.PublishedAt != nil {
		t.Fatal("create set published_at for a draft")
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("create draft called notifier %d times", len(notifier.Calls()))
	}

	in := validInput("updated-slug", "en")
	in.Title = "Updated title"
	updated, err := store.Update(ctx, created.ID, in, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Title != "Updated title" || updated.Slug != "updated-slug" {
		t.Fatalf("update returned title %q slug %q", updated.Title, updated.Slug)
	}
	if updated.Status != "draft" {
		t.Fatalf("update changed status to %q", updated.Status)
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("update draft called notifier %d times", len(notifier.Calls()))
	}

	published, err := store.SetStatus(ctx, created.ID, "published")
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if published.Status != "published" || published.PublishedAt == nil {
		t.Fatalf("publish returned status %q published_at %v", published.Status, published.PublishedAt)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("publish called notifier %d times, want 1", len(notifier.Calls()))
	}

	unpublished, err := store.SetStatus(ctx, created.ID, "draft")
	if err != nil {
		t.Fatalf("unpublish: %v", err)
	}
	if unpublished.Status != "draft" {
		t.Fatalf("unpublish status = %q", unpublished.Status)
	}
	if len(notifier.Calls()) != 2 {
		t.Fatalf("unpublish called notifier %d times, want 2", len(notifier.Calls()))
	}

	if _, err := store.Delete(ctx, created.ID, nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(notifier.Calls()) != 2 {
		t.Fatalf("delete draft called notifier %d times, want 2", len(notifier.Calls()))
	}
	if _, err := store.Get(ctx, created.ID); !errors.Is(err, content.ErrNotFound) {
		t.Fatalf("get deleted error = %v, want ErrNotFound", err)
	}
}

func TestSlugValidation(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})

	badSlugs := []string{"", "-bad", "bad-", "bad--slug", "bad_slug", "bad slug", "bad/slug"}
	for _, slug := range badSlugs {
		_, err := store.Create(t.Context(), validInput(slug, "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
		var ve content.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("slug %q error = %T %v, want ValidationError", slug, err, err)
		}
	}

	// A typed slug is canonicalised, not rejected: uppercase lowercases.
	created, err := store.Create(t.Context(), validInput("Bad", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil || created.Slug != "bad" {
		t.Errorf("typed uppercase slug = %q, %v; want it stored as bad", created.Slug, err)
	}
}

func TestImageBlockValidation(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	author := &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}

	srcErr := "body[2]: image src must be a /media/ path"
	altErr := "body[2]: image alt must be a string"
	decorativeErr := "body[2]: image decorative must be a boolean"
	decorativeAltErr := "body[2]: decorative image alt must be empty"
	widthErr := "body[2]: image width must be a positive integer"
	heightErr := "body[2]: image height must be a positive integer"
	tests := []struct {
		name    string
		fields  string
		wantErr string
	}{
		{"missing src", `"alt":"Diagram","width":640,"height":480`, srcErr},
		{"non-string src", `"src":7,"alt":"Diagram","width":640,"height":480`, srcErr},
		{"site path outside media", `"src":"/images/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
		{"protocol-relative src", `"src":"//media/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
		{"non-http URL", `"src":"ftp://example.test/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
		{"missing alt", `"src":"/media/diagram.png","width":640,"height":480`, altErr},
		{"non-string alt", `"src":"/media/diagram.png","alt":null,"width":640,"height":480`, altErr},
		{"missing width", `"src":"/media/diagram.png","alt":"Diagram","height":480`, widthErr},
		{"fractional width", `"src":"/media/diagram.png","alt":"Diagram","width":640.5,"height":480`, widthErr},
		{"zero width", `"src":"/media/diagram.png","alt":"Diagram","width":0,"height":480`, widthErr},
		{"missing height", `"src":"/media/diagram.png","alt":"Diagram","width":640`, heightErr},
		{"negative height", `"src":"/media/diagram.png","alt":"Diagram","width":640,"height":-1`, heightErr},
		{"non-number height", `"src":"/media/diagram.png","alt":"Diagram","width":640,"height":"480"`, heightErr},
		{"valid media path", `"src":"/media/diagram.png","alt":"","width":640,"height":480`, ""},
		{"valid decorative image", `"src":"/media/diagram.png","alt":"","decorative":true,"width":640,"height":480`, ""},
		{"non-boolean decorative", `"src":"/media/diagram.png","alt":"","decorative":"yes","width":640,"height":480`, decorativeErr},
		{"decorative with alt", `"src":"/media/diagram.png","alt":"Diagram","decorative":true,"width":640,"height":480`, decorativeAltErr},
		{"absolute URL", `"src":"https://cdn.example.test/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
		{"parent segment", `"src":"/media/../admin/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
		{"encoded parent segment", `"src":"/media/%2e%2e/admin/diagram.png","alt":"Diagram","width":640,"height":480`, srcErr},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput("image-block-"+strconv.Itoa(i), "en")
			in.Body = bodyWithImage(tc.fields)
			_, err := store.Create(t.Context(), in, author)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("valid image block error = %v", err)
				}
				return
			}
			var ve content.ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error = %T %v, want ValidationError", err, err)
			}
			if ve.Msg != tc.wantErr {
				t.Fatalf("validation = %q, want %q", ve.Msg, tc.wantErr)
			}
		})
	}
}

func TestStoreRejectsBadImageBlock(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	in := validInput("bad-image-block", "en")
	in.Body = json.RawMessage(`[{"_type":"image","src":"/media/chart.png","alt":"Chart","width":1.5,"height":100}]`)

	_, err := store.Create(t.Context(), in, &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	var ve content.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error = %T %v, want ValidationError", err, err)
	}
	if ve.Msg != "body[0]: image width must be a positive integer" {
		t.Fatalf("validation = %q", ve.Msg)
	}
}

func TestDuplicateAndUnknownLanguage(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	if _, err := store.Create(ctx, validInput("same-slug", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}); err != nil {
		t.Fatalf("create first entry: %v", err)
	}
	if _, err := store.Create(ctx, validInput("same-slug", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}); !errors.Is(err, content.ErrConflict) {
		t.Fatalf("duplicate error = %v, want ErrConflict", err)
	}

	_, err := store.Create(ctx, validInput("unknown-language", "xx"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	var ve content.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("unknown language error = %T %v, want ValidationError", err, err)
	}
	if ve.Msg != "unknown language" {
		t.Fatalf("unknown language validation = %q", ve.Msg)
	}
}

func TestPublishedOnlyReads(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()

	entry, err := store.Create(ctx, validInput("publish-me", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if list := listPublished(t, store, "en", "post"); len(list) != 0 {
		t.Fatalf("draft published list len = %d, want 0", len(list))
	}
	if _, _, _, err := store.GetPublished(ctx, "post", "en", "publish-me", content.Fallback{}); !errors.Is(err, content.ErrNotFound) {
		t.Fatalf("draft GetPublished error = %v, want ErrNotFound", err)
	}

	if _, err := store.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	list := listPublished(t, store, "en", "post")
	if len(list) != 1 || list[0].ID != entry.ID {
		t.Fatalf("published list = %#v, want the entry", list)
	}
	if got, _, _, err := store.GetPublished(ctx, "post", "en", "publish-me", content.Fallback{}); err != nil || got.ID != entry.ID {
		t.Fatalf("published GetPublished id/error = %v/%v", got.ID, err)
	}

	if _, err := store.SetStatus(ctx, entry.ID, "private"); err != nil {
		t.Fatalf("make private: %v", err)
	}
	if list := listPublished(t, store, "en", "post"); len(list) != 0 {
		t.Fatalf("private published list len = %d, want 0", len(list))
	}
	if _, _, _, err := store.GetPublished(ctx, "post", "en", "publish-me", content.Fallback{}); !errors.Is(err, content.ErrNotFound) {
		t.Fatalf("private GetPublished error = %v, want ErrNotFound", err)
	}
}

func TestTranslationsReturnedForTranslationGroup(t *testing.T) {
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de'), ('fr', 'fr')
		ON CONFLICT (code) DO UPDATE SET url_prefix = EXCLUDED.url_prefix, active = true`); err != nil {
		t.Fatalf("add languages: %v", err)
	}

	inEN := validInput("hello", "en")
	en, err := store.Create(ctx, inEN, &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create en: %v", err)
	}
	group := en.TranslationGroup
	inDE := validInput("hallo", "de")
	inDE.TranslationGroup = &group
	de, err := store.Create(ctx, inDE, &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create de: %v", err)
	}
	inFR := validInput("bonjour", "fr")
	inFR.TranslationGroup = &group
	if _, err := store.Create(ctx, inFR, &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor}); err != nil {
		t.Fatalf("create fr: %v", err)
	}

	for _, id := range []uuid.UUID{en.ID, de.ID} {
		if _, err := store.SetStatus(ctx, id, "published"); err != nil {
			t.Fatalf("publish %s: %v", id, err)
		}
	}

	_, translations, _, err := store.GetPublished(ctx, "post", "en", "hello", content.Fallback{})
	if err != nil {
		t.Fatalf("GetPublished: %v", err)
	}
	if len(translations) != 1 {
		t.Fatalf("translations = %#v, want only the published German translation", translations)
	}
	if translations[0].Lang != "de" || translations[0].Slug != "hallo" {
		t.Fatalf("translation = %#v, want de/hallo", translations[0])
	}
}

func TestNotifierOnlyWhenEntryWasOrBecomesPublished(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	ctx := t.Context()

	entry, err := store.Create(ctx, validInput("notify-me", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("create draft calls = %d, want 0", len(notifier.Calls()))
	}
	if _, err := store.Update(ctx, entry.ID, validInput("notify-me", "en"), nil); err != nil {
		t.Fatalf("update draft: %v", err)
	}
	if len(notifier.Calls()) != 0 {
		t.Fatalf("update draft calls = %d, want 0", len(notifier.Calls()))
	}

	if _, err := store.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("publish calls = %d, want 1", len(notifier.Calls()))
	}
	edit := validInput("notify-me", "en")
	edit.Title = "Edited while live"
	drafted, err := store.Update(ctx, entry.ID, edit, nil)
	if err != nil {
		t.Fatalf("update published: %v", err)
	}
	if len(notifier.Calls()) != 1 {
		t.Fatalf("update published calls = %d, want 1 (the edit waits in the working draft)", len(notifier.Calls()))
	}
	if _, err := store.PublishDraft(ctx, entry.ID, drafted.Version, nil); err != nil {
		t.Fatalf("publish draft: %v", err)
	}
	if len(notifier.Calls()) != 2 {
		t.Fatalf("publish draft calls = %d, want 2", len(notifier.Calls()))
	}
	if _, err := store.Delete(ctx, entry.ID, nil); err != nil {
		t.Fatalf("delete published: %v", err)
	}
	if len(notifier.Calls()) != 3 {
		t.Fatalf("delete published calls = %d, want 3", len(notifier.Calls()))
	}

	draft, err := store.Create(ctx, validInput("quiet-draft", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create quiet draft: %v", err)
	}
	if _, err := store.Delete(ctx, draft.ID, nil); err != nil {
		t.Fatalf("delete draft: %v", err)
	}
	if len(notifier.Calls()) != 3 {
		t.Fatalf("delete draft calls = %d, want 3", len(notifier.Calls()))
	}
}

func TestPublishingClosedCommentsPurgesTheEntryPage(t *testing.T) {
	pool := testdb.Open(t)
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	ctx := t.Context()
	entry, err := store.Create(ctx, validInput("close-comments-tag", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.SetStatus(ctx, entry.ID, "published"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	edit := validInput("close-comments-tag", "en")
	closed := true
	edit.CommentsClosed = &closed
	drafted, err := store.Update(ctx, entry.ID, edit, nil)
	if err != nil {
		t.Fatalf("close comments in the draft: %v", err)
	}
	notifier.Reset()
	if _, err := store.PublishDraft(ctx, entry.ID, drafted.Version, nil); err != nil {
		t.Fatalf("publish the closing change: %v", err)
	}
	want := "entry:" + entry.ID.String()
	if len(notifier.Calls()) != 1 || !slices.Contains(notifier.Calls()[0], want) {
		t.Fatalf("closing comments notified %v, want one publish with %q", notifier.Calls(), want)
	}
}

func TestUpdateLanguageDetachesEntryTerms(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("add de language: %v", err)
	}
	notifier := &testdb.Notifier{}
	store := content.NewStore(pool, notifier)
	termStore := terms.NewStore(pool, notifier)

	entry, err := store.Create(ctx, validInput("language-move", "en"), &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor})
	if err != nil {
		t.Fatalf("create entry: %v", err)
	}
	term, err := termStore.Create(ctx, terms.Input{
		Taxonomy: "tag", Lang: "en", Slug: "language-move-tag", Name: "Language move tag",
	})
	if err != nil {
		t.Fatalf("create term: %v", err)
	}
	if err := termStore.SetEntryTerms(ctx, entry.ID, []uuid.UUID{term.ID}); err != nil {
		t.Fatalf("assign term: %v", err)
	}

	updated, err := store.Update(ctx, entry.ID, validInput("language-move", "de"), nil)
	if err != nil {
		t.Fatalf("change entry language: %v", err)
	}
	if updated.Lang != "de" {
		t.Fatalf("updated lang = %q, want de", updated.Lang)
	}
	var links int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM entry_terms WHERE entry_id = $1`, entry.ID).Scan(&links); err != nil {
		t.Fatalf("count entry terms: %v", err)
	}
	if links != 0 {
		t.Fatalf("language change left %d entry term links, want 0", links)
	}
}

func TestTagsForChangeIncludesListForBodyAndSEOEdits(t *testing.T) {
	before := content.Entry{
		Type:   "post",
		Slug:   "hello",
		Lang:   "en",
		Status: "published",
		Title:  "Hello",
		Body:   json.RawMessage(`[{"_type":"block"}]`),
		SEO:    json.RawMessage(`{"description":"Before"}`),
	}

	bodyEdit := before
	bodyEdit.Body = json.RawMessage(`[{"_type":"block","children":[]}]`)
	if tags := content.TagsForChange(before, bodyEdit, false); !slices.Contains(tags, "list:post:en") {
		t.Fatalf("body edit tags = %#v, want list:post:en", tags)
	}

	seoEdit := before
	seoEdit.SEO = json.RawMessage(`{"description":"After"}`)
	if tags := content.TagsForChange(before, seoEdit, false); !slices.Contains(tags, "list:post:en") {
		t.Fatalf("SEO edit tags = %#v, want list:post:en", tags)
	}

	if tags := content.TagsForChange(before, before, false); slices.Contains(tags, "list:post:en") {
		t.Fatalf("unchanged entry tags = %#v, do not want list:post:en", tags)
	}
}

func TestPublishingAPageRecordsItsLanguageTag(t *testing.T) {
	before := content.Entry{Type: "page", Slug: "home", Lang: "en", Status: "draft", Title: "Home"}
	published := before
	published.Status = "published"
	if tags := content.TagsForChange(before, published, false); !slices.Contains(tags, "lang:en") {
		t.Fatalf("publish homepage tags = %#v, want lang:en", tags)
	}
}

func TestPublicChangeTagsAddsSiteOnlyForNavigationChanges(t *testing.T) {
	before := content.Entry{Type: "post", Slug: "hello", Lang: "en", Status: "scheduled", Title: "Hello"}
	published := before
	published.Status = "published"
	tags := content.PublicChangeTags(before, published, false, true, false, []string{"term:t1"})
	for _, want := range []string{"list:post:en", "term:t1", "site"} {
		if !slices.Contains(tags, want) {
			t.Fatalf("publish tags = %#v, want %q", tags, want)
		}
	}
	if slices.Contains(tags, "redirects") {
		t.Fatalf("publish tags = %#v, do not want redirects", tags)
	}

	retitled := published
	retitled.Title = "Hello again"
	if tags := content.PublicChangeTags(published, retitled, false, true, false, nil); slices.Contains(tags, "site") {
		t.Fatalf("retitle tags = %#v, do not want site", tags)
	}

	moved := published
	moved.Slug = "moved"
	if tags := content.PublicChangeTags(published, moved, false, false, true, nil); !slices.Contains(tags, "redirects") || slices.Contains(tags, "site") {
		t.Fatalf("move tags = %#v, want redirects and no site", tags)
	}
}

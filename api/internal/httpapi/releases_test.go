package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/releases"
	"gocms/api/internal/testdb"
)

type publishCallRecorder struct {
	inner   deploy.PublicChangeNotifier
	mu      sync.Mutex
	calls   [][]string
	changes []deploy.Change
}

func (r *publishCallRecorder) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...deploy.Change) error {
	if err := r.inner.PublicContentChangedTx(ctx, tx, tags, changes...); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string(nil), tags...))
	r.changes = append(r.changes, changes...)
	return nil
}

func (r *publishCallRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func releaseApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *publishCallRecorder) {
	t.Helper()
	recorder := &publishCallRecorder{}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		recorder.inner = d.Deploys
		publishStore := content.NewStore(d.Pool, recorder)
		d.Releases = releases.NewStore(d.Pool, publishStore)
	})
	return app, pool, recorder
}

func releaseUser(t *testing.T, pool *pgxpool.Pool, role auth.Role) (opsCaller, *auth.User) {
	t.Helper()
	caller := opsUser(t, pool, string(role))
	return caller, &auth.User{ID: caller.id, Role: role}
}

func createReleaseEntry(t *testing.T, pool *pgxpool.Pool, user *auth.User, typ, slug, title string) content.Entry {
	t.Helper()
	store := content.NewStore(pool, &testdb.Notifier{})
	entry, err := store.Create(t.Context(), content.Input{Type: typ, Slug: slug, Lang: "en", Title: title}, user)
	if err != nil {
		t.Fatalf("create entry %s: %v", slug, err)
	}
	return entry
}

func releaseByPOST(t *testing.T, app *fiber.App, token, name string) releases.Release {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases", token, map[string]any{"name": name})
	if status != http.StatusCreated {
		t.Fatalf("create release = %d %s", status, raw)
	}
	return decodeData[releases.Release](t, raw)
}

func addToRelease(t *testing.T, app *fiber.App, token string, releaseID, entryID uuid.UUID, want int) []byte {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+releaseID.String()+"/entries", token, map[string]any{"entry_id": entryID})
	if status != want {
		t.Fatalf("add entry to release = %d %s, want %d", status, raw, want)
	}
	return raw
}

func getRelease(t *testing.T, app *fiber.App, token string, id uuid.UUID) releases.Release {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases/"+id.String(), token, nil)
	if status != http.StatusOK {
		t.Fatalf("get release = %d %s", status, raw)
	}
	return decodeData[releases.Release](t, raw)
}

func releaseEntry(entries []releases.Entry, id uuid.UUID) (releases.Entry, bool) {
	for _, entry := range entries {
		if entry.EntryID == id {
			return entry, true
		}
	}
	return releases.Entry{}, false
}

func TestReleaseEntriesFollowEntryVisibility(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	release := releaseByPOST(t, app, editor.token, "Shared release")
	own := createReleaseEntry(t, pool, authorUser, "post", "visible-own-"+suffix, "Visible own draft")
	foreign := createReleaseEntry(t, pool, otherUser, "post", "visible-foreign-"+suffix, "Foreign draft")
	raw := addToRelease(t, app, editor.token, release.ID, own.ID, http.StatusOK)
	var added struct {
		Created *bool `json:"created"`
	}
	if err := json.Unmarshal(raw, &added); err != nil {
		t.Fatal(err)
	}
	if added.Created == nil || !*added.Created {
		t.Fatalf("first add = %s, want created true", raw)
	}
	addToRelease(t, app, editor.token, release.ID, foreign.ID, http.StatusOK)

	// The entry's releases are read like the entry: the author sees the
	// release holding their own entry, and another author's entry is 403.
	status, raw := opsJSON(t, app, http.MethodGet, "/api/v1/admin/entries/"+own.ID.String()+"/releases", author.token, nil)
	if status != http.StatusOK {
		t.Fatalf("own entry releases = %d %s", status, raw)
	}
	holding := decodeData[[]releases.Release](t, raw)
	if len(holding) != 1 || holding[0].ID != release.ID || holding[0].EntryCount != 1 {
		t.Fatalf("own entry releases = %+v, want only %s counting one visible entry", holding, release.ID)
	}
	status, raw = opsJSON(t, app, http.MethodGet, "/api/v1/admin/entries/"+foreign.ID.String()+"/releases", author.token, nil)
	if status != http.StatusForbidden {
		t.Fatalf("foreign entry releases = %d %s, want 403", status, raw)
	}

	detail := getRelease(t, app, author.token, release.ID)
	if len(detail.Entries) != 1 || detail.Entries[0].EntryID != own.ID {
		t.Fatalf("author release entries = %+v, want only their own entry %s", detail.Entries, own.ID)
	}

	status, raw = opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases", author.token, nil)
	if status != http.StatusOK {
		t.Fatalf("list releases = %d %s", status, raw)
	}
	var out struct {
		Data []releases.Release `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	listed, ok := releaseFromList(out.Data, release.ID)
	if !ok {
		t.Fatalf("release %s missing from list %+v", release.ID, out.Data)
	}
	if listed.EntryCount != 1 || listed.ReadyCount != 1 {
		t.Fatalf("listed counts for an author = entry %d ready %d, want 1 and 1", listed.EntryCount, listed.ReadyCount)
	}
}

func TestEntryReleasesRequireEntriesReadScope(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	entry := createReleaseEntry(t, pool, editorUser, "post", "scoped-releases-"+uuid.NewString()[:8], "Scoped releases")
	withoutRead := scopedToken(t, pool, editor.id, auth.CapEntriesCreate)
	withRead := scopedToken(t, pool, editor.id, auth.CapEntriesRead)
	path := "/api/v1/admin/entries/" + entry.ID.String() + "/releases"

	status, raw := opsJSON(t, app, http.MethodGet, path, withoutRead, nil)
	if status != http.StatusForbidden {
		t.Fatalf("entry releases without entries:read = %d %s, want 403", status, raw)
	}
	status, raw = opsJSON(t, app, http.MethodGet, path, withRead, nil)
	if status != http.StatusOK {
		t.Fatalf("entry releases with entries:read = %d %s, want 200", status, raw)
	}
}

func releaseFromList(list []releases.Release, id uuid.UUID) (releases.Release, bool) {
	for _, release := range list {
		if release.ID == id {
			return release, true
		}
	}
	return releases.Release{}, false
}

func TestReleaseLifecycleThroughAPI(t *testing.T) {
	app, pool, recorder := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})
	suffix := uuid.NewString()[:8]

	release := releaseByPOST(t, app, editor.token, "Spring launch")
	if release.Status != "open" || release.OwnerID == nil || *release.OwnerID != editor.id {
		t.Fatalf("created release status %q owner %v, want open owned by editor", release.Status, release.OwnerID)
	}

	post := createReleaseEntry(t, pool, editorUser, "post", "release-post-"+suffix, "Pinned post")
	page, err := store.Create(t.Context(), content.Input{Type: "page", Slug: "release-page-" + suffix, Lang: "en", Title: "Live page"}, editorUser)
	if err != nil {
		t.Fatal(err)
	}
	page, err = store.SetStatus(t.Context(), page.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(t.Context(), page.ID, content.Input{Type: "page", Slug: page.Slug, Lang: "en", Title: "Pinned page"}, editorUser, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}

	addToRelease(t, app, editor.token, release.ID, post.ID, http.StatusOK)
	addToRelease(t, app, editor.token, release.ID, page.ID, http.StatusOK)
	detail := getRelease(t, app, editor.token, release.ID)
	if len(detail.Entries) != 2 {
		t.Fatalf("release entries = %d, want 2", len(detail.Entries))
	}
	postPin, ok := releaseEntry(detail.Entries, post.ID)
	if !ok || postPin.Kind != "new" || !postPin.Ready || postPin.ChangedSincePin || postPin.Lang != "en" || postPin.Stage != "draft" {
		t.Fatalf("post pin = %+v present %v", postPin, ok)
	}
	pagePin, ok := releaseEntry(detail.Entries, page.ID)
	if !ok || pagePin.Kind != "update" || !pagePin.Ready || pagePin.ChangedSincePin || pagePin.Stage != "published" {
		t.Fatalf("page pin = %+v present %v", pagePin, ok)
	}

	second := releaseByPOST(t, app, editor.token, "Second release")
	raw := addToRelease(t, app, editor.token, second.ID, post.ID, http.StatusConflict)
	if !strings.Contains(string(raw), "already in an open or scheduled release") {
		t.Fatalf("second release conflict body = %s", raw)
	}

	if _, err := store.Save(t.Context(), page.ID, content.Input{Type: "page", Slug: page.Slug, Lang: "en", Title: "Changed after pin"}, editorUser, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	detail = getRelease(t, app, editor.token, release.ID)
	pagePin, _ = releaseEntry(detail.Entries, page.ID)
	if !pagePin.ChangedSincePin {
		t.Fatalf("page after draft change = %+v, want changed_since_pin true", pagePin)
	}
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", editor.token, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "Live page") {
		t.Fatalf("stale publish = %d %s, want 409 naming the page", status, raw)
	}
	postNow, err := store.Get(t.Context(), post.ID)
	if err != nil {
		t.Fatal(err)
	}
	pageNow, err := store.Get(t.Context(), page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if postNow.Status != "draft" || pageNow.Title != "Live page" {
		t.Fatalf("after refused publish post status %q page title %q, nothing should publish", postNow.Status, pageNow.Title)
	}

	// Adding a member again leaves its pin alone and says it was not created.
	raw = addToRelease(t, app, editor.token, release.ID, page.ID, http.StatusOK)
	var again struct {
		Created *bool `json:"created"`
	}
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	if again.Created == nil || *again.Created {
		t.Fatalf("second add = %s, want created false", raw)
	}
	detail = getRelease(t, app, editor.token, release.ID)
	pagePin, _ = releaseEntry(detail.Entries, page.ID)
	if !pagePin.ChangedSincePin {
		t.Fatalf("page after second add = %+v, want the old pin kept", pagePin)
	}
	status, raw = opsJSON(t, app, http.MethodPut, "/api/v1/admin/releases/"+release.ID.String()+"/entries/"+page.ID.String(), editor.token, map[string]any{"use": "latest"})
	if status != http.StatusOK {
		t.Fatalf("use latest = %d %s", status, raw)
	}
	detail = getRelease(t, app, editor.token, release.ID)
	pagePin, _ = releaseEntry(detail.Entries, page.ID)
	if pagePin.ChangedSincePin {
		t.Fatalf("page after re-pin = %+v, want changed_since_pin false", pagePin)
	}

	status, raw = opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", editor.token, nil)
	if status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	published := decodeData[releases.Release](t, raw)
	if published.Status != "published" {
		t.Fatalf("published release status = %q", published.Status)
	}
	postNow, err = store.Get(t.Context(), post.ID)
	if err != nil {
		t.Fatal(err)
	}
	pageNow, err = store.Get(t.Context(), page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if postNow.Status != "published" || postNow.Title != "Pinned post" || pageNow.Title != "Changed after pin" {
		t.Fatalf("published entries = post %q/%q page %q/%q", postNow.Status, postNow.Title, pageNow.Status, pageNow.Title)
	}
	if recorder.count() != 1 {
		t.Fatalf("release publish notifier calls = %d, want 1", recorder.count())
	}
	recorder.mu.Lock()
	changes := slices.Clone(recorder.changes)
	recorder.mu.Unlock()
	wantSummary := "Published release '" + published.Name + "'"
	if len(changes) != 1 || changes[0].Kind != deploy.KindPublish || changes[0].Summary != wantSummary ||
		changes[0].ActorID == nil || *changes[0].ActorID != editor.id {
		t.Fatalf("release publish changes = %+v, want one publish by the editor with summary %q", changes, wantSummary)
	}
	var queued int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'static_deploy'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 1 {
		t.Fatalf("queued static deploy jobs = %d, want 1", queued)
	}
}

func TestReleaseAuthorPermissions(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	release := releaseByPOST(t, app, editor.token, "Author release")
	own := createReleaseEntry(t, pool, authorUser, "post", "author-own-"+suffix, "Author draft")
	foreign := createReleaseEntry(t, pool, otherUser, "post", "author-other-"+suffix, "Other draft")

	addToRelease(t, app, author.token, release.ID, own.ID, http.StatusOK)
	addToRelease(t, app, author.token, release.ID, foreign.ID, http.StatusForbidden)
	addToRelease(t, app, editor.token, release.ID, foreign.ID, http.StatusOK)

	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", author.token, nil)
	if status != http.StatusForbidden {
		t.Fatalf("author publish with foreign entry = %d %s, want 403", status, raw)
	}
	store := content.NewStore(pool, &testdb.Notifier{})
	for _, entry := range []content.Entry{own, foreign} {
		now, err := store.Get(t.Context(), entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		if now.Status != "draft" {
			t.Fatalf("entry %s status after forbidden publish = %q, want draft", entry.ID, now.Status)
		}
	}
}

func TestReleaseTrashConflictAndRemoveEntry(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})
	suffix := uuid.NewString()[:8]

	release := releaseByPOST(t, app, editor.token, "Trash check")
	trashed := createReleaseEntry(t, pool, editorUser, "post", "release-trash-"+suffix, "Trashed entry")
	kept := createReleaseEntry(t, pool, editorUser, "post", "release-kept-"+suffix, "Kept entry")
	addToRelease(t, app, editor.token, release.ID, trashed.ID, http.StatusOK)
	addToRelease(t, app, editor.token, release.ID, kept.ID, http.StatusOK)

	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+trashed.ID.String()+"/status", editor.token, map[string]any{"status": "trash"})
	if status != http.StatusOK {
		t.Fatalf("trash entry = %d %s", status, raw)
	}
	status, raw = opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", editor.token, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "Trashed entry") {
		t.Fatalf("publish with trashed entry = %d %s, want 409 naming it", status, raw)
	}
	keptNow, err := store.Get(t.Context(), kept.ID)
	if err != nil {
		t.Fatal(err)
	}
	if keptNow.Status != "draft" {
		t.Fatalf("kept entry status = %q, want draft after rolled-back publish", keptNow.Status)
	}

	before, err := store.Get(t.Context(), trashed.ID)
	if err != nil {
		t.Fatal(err)
	}
	status, raw = opsJSON(t, app, http.MethodDelete, "/api/v1/admin/releases/"+release.ID.String()+"/entries/"+trashed.ID.String(), editor.token, nil)
	if status != http.StatusNoContent {
		t.Fatalf("remove entry = %d %s", status, raw)
	}
	detail := getRelease(t, app, editor.token, release.ID)
	if _, present := releaseEntry(detail.Entries, trashed.ID); present {
		t.Fatalf("removed entry still in release: %+v", detail.Entries)
	}
	after, err := store.Get(t.Context(), trashed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != before.Status || after.Version != before.Version || after.Title != before.Title {
		t.Fatalf("entry changed by release removal: before %+v after %+v", before, after)
	}
}

func TestReleaseListClampAndCounts(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	for i := range 105 {
		if _, err := pool.Exec(t.Context(), `INSERT INTO releases (id, name, owner_id) VALUES ($1, $2, $3)`,
			uuid.New(), fmt.Sprintf("Release %03d", i), editor.id); err != nil {
			t.Fatal(err)
		}
	}
	status, raw := opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases?limit=500", editor.token, nil)
	if status != http.StatusOK {
		t.Fatalf("list releases = %d %s", status, raw)
	}
	var out struct {
		Data   []releases.Release `json:"data"`
		Counts map[string]int64   `json:"counts"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data) != 100 {
		t.Fatalf("list with limit=500 returned %d rows, want 100", len(out.Data))
	}
	if out.Counts["open"] != 105 || out.Counts["published"] != 0 {
		t.Fatalf("counts = %+v, want 105 open and 0 published", out.Counts)
	}
}

func TestReleaseListFiltersByStatusOnTheServer(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	insert := func(status, createdAt string) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if _, err := pool.Exec(t.Context(), `INSERT INTO releases (id, name, owner_id, status, publish_at, created_at)
			VALUES ($1, $2, $3, $2, CASE WHEN $2 = 'scheduled' THEN now() + interval '1 day' END, $4::timestamptz)`,
			id, status, editor.id, createdAt); err != nil {
			t.Fatal(err)
		}
		return id
	}
	open := insert("open", "2026-01-01")
	scheduled := insert("scheduled", "2026-01-02")
	for range 101 {
		insert("published", "2026-02-01")
	}

	type page struct {
		Data   []releases.Release `json:"data"`
		Counts map[string]int64   `json:"counts"`
	}
	list := func(query string) page {
		t.Helper()
		var out page
		if err := json.Unmarshal(mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases?"+query, editor.token, nil)), &out); err != nil {
			t.Fatal(err)
		}
		if out.Counts["open"] != 1 || out.Counts["scheduled"] != 1 || out.Counts["published"] != 101 || out.Counts["failed"] != 0 {
			t.Fatalf("counts for %s = %v, want every release counted", query, out.Counts)
		}
		return out
	}
	if got := list("status=open").Data; len(got) != 1 || got[0].ID != open {
		t.Fatalf("status=open returned %d releases, want only the one older than the newest 100", len(got))
	}
	if got := list("status=open,scheduled").Data; len(got) != 2 || got[0].ID != scheduled || got[1].ID != open {
		t.Fatalf("status=open,scheduled returned %d releases, want both, newest first", len(got))
	}
	if got := list("status=published&limit=500&offset=100").Data; len(got) != 1 {
		t.Fatalf("second page of published = %d releases, want 1", len(got))
	}
	for _, query := range []string{"status=nope", "status=open,", "status=open,nope"} {
		if status, raw := opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases?"+query, editor.token, nil); status != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", query, status, raw)
		}
	}
}

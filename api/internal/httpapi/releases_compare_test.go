package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/previews"
	"gocms/api/internal/releases"
	"gocms/api/internal/testdb"
)

type releaseLinkResponse struct {
	previews.Link
	Token string `json:"token"`
	URL   string `json:"url"`
}

func releaseEntryURL(releaseID, entryID uuid.UUID, tail string) string {
	return "/api/v1/admin/releases/" + releaseID.String() + "/entries/" + entryID.String() + tail
}

func compareEntry(t *testing.T, app *fiber.App, token string, releaseID, entryID uuid.UUID) releases.Comparison {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodGet, releaseEntryURL(releaseID, entryID, "/compare"), token, nil)
	if status != http.StatusOK {
		t.Fatalf("compare = %d %s", status, raw)
	}
	return decodeData[releases.Comparison](t, raw)
}

func chooseVersion(t *testing.T, app *fiber.App, token string, releaseID, entryID uuid.UUID, use string, want int) {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPut, releaseEntryURL(releaseID, entryID, ""), token, map[string]any{"use": use})
	if status != want {
		t.Fatalf("use %s = %d %s, want %d", use, status, raw, want)
	}
}

func saveTitle(t *testing.T, store *content.Store, e content.Entry, title string, u *auth.User) {
	t.Helper()
	if _, err := store.Save(t.Context(), e.ID, content.Input{Type: e.Type, Slug: e.Slug, Lang: "en", Title: title}, u, content.SaveOptions{}); err != nil {
		t.Fatalf("save %q: %v", title, err)
	}
}

func TestReleaseCompareKeepPinnedOrUseLatest(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})
	slug := "compare-" + uuid.NewString()[:8]

	page := createReleaseEntry(t, pool, editorUser, "page", slug, "Original")
	page, err := store.SetStatus(t.Context(), page.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	saveTitle(t, store, page, "Pinned title", editorUser)
	release := releaseByPOST(t, app, editor.token, "Compare release")
	addToRelease(t, app, editor.token, release.ID, page.ID, http.StatusOK)

	// A change after the pin shows in the release and in the comparison.
	saveTitle(t, store, page, "Newer title", editorUser)
	pin, _ := releaseEntry(getRelease(t, app, editor.token, release.ID).Entries, page.ID)
	if !pin.ChangedSincePin {
		t.Fatalf("pin after a change = %+v, want changed_since_pin", pin)
	}
	cmp := compareEntry(t, app, editor.token, release.ID, page.ID)
	if cmp.Pinned.Title != "Pinned title" || cmp.Latest.Title != "Newer title" || !cmp.ChangedSincePin {
		t.Fatalf("compare = %+v, want pinned and newer titles", cmp)
	}

	// Using the latest re-pins it: nothing differs.
	chooseVersion(t, app, editor.token, release.ID, page.ID, "latest", http.StatusOK)
	pin, _ = releaseEntry(getRelease(t, app, editor.token, release.ID).Entries, page.ID)
	cmp = compareEntry(t, app, editor.token, release.ID, page.ID)
	if pin.ChangedSincePin || cmp.ChangedSincePin || cmp.Pinned.Title != "Newer title" || cmp.Latest.Title != "Newer title" {
		t.Fatalf("after latest: pin %+v compare %+v, want the same text on both sides", pin, cmp)
	}

	// Keeping the pin publishes it and leaves the newer change as the draft.
	saveTitle(t, store, page, "Newest title", editorUser)
	chooseVersion(t, app, editor.token, release.ID, page.ID, "pinned", http.StatusOK)
	pin, _ = releaseEntry(getRelease(t, app, editor.token, release.ID).Entries, page.ID)
	if pin.ChangedSincePin || !pin.Ready {
		t.Fatalf("pin after keeping it = %+v, want unchanged and ready", pin)
	}
	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", editor.token, nil); status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	var liveTitle string
	if err := pool.QueryRow(t.Context(), `SELECT title FROM entries WHERE id = $1`, page.ID).Scan(&liveTitle); err != nil {
		t.Fatal(err)
	}
	if liveTitle != "Newer title" {
		t.Fatalf("live title = %q, want the pinned %q", liveTitle, "Newer title")
	}
	working, err := store.GetForEdit(t.Context(), page.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !working.HasDraft || working.Title != "Newest title" {
		t.Fatalf("working draft = %v %q, want the newer change kept", working.HasDraft, working.Title)
	}

	// A published release no longer takes a choice.
	chooseVersion(t, app, editor.token, release.ID, page.ID, "latest", http.StatusConflict)
}

func TestReleaseChoiceRejectsUnknownUse(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	post := createReleaseEntry(t, pool, editorUser, "post", "use-"+uuid.NewString()[:8], "Post")
	release := releaseByPOST(t, app, editor.token, "Use release")
	addToRelease(t, app, editor.token, release.ID, post.ID, http.StatusOK)
	chooseVersion(t, app, editor.token, release.ID, post.ID, "sometimes", http.StatusUnprocessableEntity)
	chooseVersion(t, app, editor.token, release.ID, uuid.New(), "latest", http.StatusNotFound)
}

func TestReleasePreviewLinkShowsPinnedContent(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})
	suffix := uuid.NewString()[:8]

	page := createReleaseEntry(t, pool, editorUser, "page", "prev-page-"+suffix, "Page original")
	page, err := store.SetStatus(t.Context(), page.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	saveTitle(t, store, page, "Page pinned", editorUser)
	post := createReleaseEntry(t, pool, editorUser, "post", "prev-post-"+suffix, "Post pinned")
	release := releaseByPOST(t, app, editor.token, "Preview release")
	previewURL := "/api/v1/admin/releases/" + release.ID.String() + "/preview"
	if status, raw := opsJSON(t, app, http.MethodPost, previewURL, editor.token, nil); status != http.StatusConflict {
		t.Fatalf("preview of an empty release = %d %s, want 409", status, raw)
	}
	addToRelease(t, app, editor.token, release.ID, page.ID, http.StatusOK)
	addToRelease(t, app, editor.token, release.ID, post.ID, http.StatusOK)
	saveTitle(t, store, page, "Page newer", editorUser)

	status, raw := opsJSON(t, app, http.MethodPost, previewURL, editor.token, nil)
	if status != http.StatusCreated {
		t.Fatalf("create release preview = %d %s", status, raw)
	}
	link := decodeData[releaseLinkResponse](t, raw)
	if link.ReleaseID == nil || *link.ReleaseID != release.ID || link.EntryID != nil || !strings.HasSuffix(link.URL, "/preview/"+link.Token+"/") {
		t.Fatalf("link = %+v", link)
	}

	status, raw = opsJSON(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": link.Token})
	if status != http.StatusOK {
		t.Fatalf("open release preview without signing in = %d %s", status, raw)
	}
	var opened struct {
		Entries []struct {
			ID    uuid.UUID `json:"id"`
			Title string    `json:"title"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	titles := map[uuid.UUID]string{}
	for _, e := range opened.Entries {
		titles[e.ID] = e.Title
	}
	if len(titles) != 2 || titles[page.ID] != "Page pinned" || titles[post.ID] != "Post pinned" {
		t.Fatalf("release preview titles = %v, want the pinned content of both entries", titles)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE preview_links SET expires_at = now() - interval '1 second' WHERE id = $1`, link.ID); err != nil {
		t.Fatal(err)
	}
	if status, raw = opsJSON(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": link.Token}); status != http.StatusGone {
		t.Fatalf("open an expired release link = %d %s, want 410", status, raw)
	}
}

func TestReleaseComparePinAndPreviewNeedAccessToTheEntry(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	own := createReleaseEntry(t, pool, authorUser, "post", "acc-own-"+suffix, "Own")
	foreign := createReleaseEntry(t, pool, otherUser, "post", "acc-foreign-"+suffix, "Foreign")
	release := releaseByPOST(t, app, editor.token, "Access release")
	addToRelease(t, app, editor.token, release.ID, own.ID, http.StatusOK)
	addToRelease(t, app, editor.token, release.ID, foreign.ID, http.StatusOK)

	if status, raw := opsJSON(t, app, http.MethodGet, releaseEntryURL(release.ID, foreign.ID, "/compare"), author.token, nil); status != http.StatusForbidden {
		t.Fatalf("compare of an entry the author cannot read = %d %s, want 403", status, raw)
	}
	chooseVersion(t, app, author.token, release.ID, foreign.ID, "latest", http.StatusForbidden)
	chooseVersion(t, app, author.token, release.ID, foreign.ID, "pinned", http.StatusForbidden)
	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/preview", author.token, nil); status != http.StatusForbidden {
		t.Fatalf("release preview with an entry the author cannot preview = %d %s, want 403", status, raw)
	}
	var links int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM preview_links WHERE release_id = $1`, release.ID).Scan(&links); err != nil || links != 0 {
		t.Fatalf("release links after the refusals = %d %v, want none", links, err)
	}
	// The author's own entry is still fine to compare and choose.
	compareEntry(t, app, author.token, release.ID, own.ID)
	chooseVersion(t, app, author.token, release.ID, own.ID, "latest", http.StatusOK)
}

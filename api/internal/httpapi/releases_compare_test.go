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

func openReleaseLink(t *testing.T, app *fiber.App, token string) (int, []byte) {
	t.Helper()
	return opsJSON(t, app, http.MethodPost, "/api/public/v1/preview", "", map[string]any{"token": token})
}

func openedEntryIDs(t *testing.T, raw []byte) map[uuid.UUID]bool {
	t.Helper()
	var opened struct {
		Entries []struct {
			ID uuid.UUID `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	for _, e := range opened.Entries {
		ids[e.ID] = true
	}
	return ids
}

func createReleaseLink(t *testing.T, app *fiber.App, token string, releaseID uuid.UUID) releaseLinkResponse {
	t.Helper()
	status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+releaseID.String()+"/preview", token, nil)
	if status != http.StatusCreated {
		t.Fatalf("create release link = %d %s", status, raw)
	}
	return decodeData[releaseLinkResponse](t, raw)
}

func TestReleaseLinkShowsOnlyWhatItsCreatorMayStillPreview(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	own := createReleaseEntry(t, pool, authorUser, "post", "scope-own-"+suffix, "Own draft")
	foreign := createReleaseEntry(t, pool, otherUser, "post", "scope-foreign-"+suffix, "Foreign draft")
	release := releaseByPOST(t, app, editor.token, "Scope release")
	addToRelease(t, app, editor.token, release.ID, own.ID, http.StatusOK)
	link := createReleaseLink(t, app, author.token, release.ID)

	// An editor adds another author's draft after the link was made.
	addToRelease(t, app, editor.token, release.ID, foreign.ID, http.StatusOK)

	status, raw := openReleaseLink(t, app, link.Token)
	if status != http.StatusOK {
		t.Fatalf("open = %d %s", status, raw)
	}
	if ids := openedEntryIDs(t, raw); !ids[own.ID] || ids[foreign.ID] || len(ids) != 1 {
		t.Fatalf("link shows %v, want only the creator's own draft %s", ids, own.ID)
	}

	// A creator who is deactivated, or deleted, opens nothing.
	if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = now() WHERE id = $1`, authorUser.ID); err != nil {
		t.Fatal(err)
	}
	if status, raw = openReleaseLink(t, app, link.Token); status != http.StatusNotFound {
		t.Fatalf("open after the creator was deactivated = %d %s, want 404", status, raw)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET deactivated_at = NULL WHERE id = $1`, authorUser.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE preview_links SET created_by = NULL WHERE id = $1`, link.ID); err != nil {
		t.Fatal(err)
	}
	if status, raw = openReleaseLink(t, app, link.Token); status != http.StatusNotFound {
		t.Fatalf("open a link with no creator = %d %s, want 404", status, raw)
	}
}

func TestReleaseLinkStaysWithinTheScopesOfItsToken(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]
	scoped := issue(t, auth.NewStore(pool), editorUser.ID, auth.NewToken{Name: "own only", Scopes: []string{
		string(auth.CapEntriesRead), string(auth.CapEntriesEditOwn), string(auth.CapEntriesPublishOwn),
	}})

	own := createReleaseEntry(t, pool, editorUser, "post", "token-own-"+suffix, "Own draft")
	foreign := createReleaseEntry(t, pool, otherUser, "post", "token-foreign-"+suffix, "Foreign draft")
	release := releaseByPOST(t, app, editor.token, "Scoped release")
	addToRelease(t, app, editor.token, release.ID, own.ID, http.StatusOK)
	byToken := createReleaseLink(t, app, scoped, release.ID)
	byEditor := createReleaseLink(t, app, editor.token, release.ID)
	addToRelease(t, app, editor.token, release.ID, foreign.ID, http.StatusOK)

	opened := func(link releaseLinkResponse) map[uuid.UUID]bool {
		t.Helper()
		return openedEntryIDs(t, mustStatus(t, http.StatusOK)(openReleaseLink(t, app, link.Token)))
	}
	if ids := opened(byToken); len(ids) != 1 || !ids[own.ID] {
		t.Fatalf("scoped token's link shows %v, want only %s, which its scopes reach", ids, own.ID)
	}
	if ids := opened(byEditor); len(ids) != 2 {
		t.Fatalf("editor's own link shows %v, want both entries", ids)
	}

	if status, raw := opsJSON(t, app, http.MethodDelete, releaseEntryURL(release.ID, own.ID, ""), editor.token, nil); status != http.StatusNoContent {
		t.Fatalf("remove the own entry = %d %s", status, raw)
	}
	list := decodeData[[]previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet,
		"/api/v1/admin/releases/"+release.ID.String()+"/preview-links", editor.token, nil)))
	if len(list) != 2 || list[0].Status != "active" || list[1].ID != byToken.ID || list[1].Status != "suspended" {
		t.Fatalf("list = %+v, want the scoped token's link suspended and the editor's active", list)
	}
	if status, raw := openReleaseLink(t, app, byToken.Token); status != http.StatusNotFound {
		t.Fatalf("open the suspended link = %d %s, want 404", status, raw)
	}
}

func TestReleaseLinksCanBeListedAndTurnedOff(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	own := createReleaseEntry(t, pool, authorUser, "post", "links-own-"+suffix, "Own")
	other := createReleaseEntry(t, pool, editorUser, "post", "links-other-"+suffix, "Other")
	release := releaseByPOST(t, app, editor.token, "Links release")
	addToRelease(t, app, editor.token, release.ID, own.ID, http.StatusOK)
	base := "/api/v1/admin/releases/" + release.ID.String() + "/preview-links"
	// An entry link must not show up in a release's list.
	entryLink := decodeData[releaseLinkResponse](t, mustStatus(t, http.StatusCreated)(opsJSON(t, app, http.MethodPost,
		"/api/v1/admin/entries/"+other.ID.String()+"/preview-links", editor.token, nil)))

	byAuthor := createReleaseLink(t, app, author.token, release.ID)
	byEditor := createReleaseLink(t, app, editor.token, release.ID)

	list := decodeData[[]previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet, base, editor.token, nil)))
	if len(list) != 2 || list[0].ID != byEditor.ID || list[1].ID != byAuthor.ID {
		t.Fatalf("list = %+v, want the two release links, newest first", list)
	}
	for _, l := range list {
		if l.ID == entryLink.ID {
			t.Fatalf("the entry's link is in the release's list")
		}
	}

	// An author, who is not the release's owner, sees only the link they made.
	list = decodeData[[]previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet, base, author.token, nil)))
	if len(list) != 1 || list[0].ID != byAuthor.ID {
		t.Fatalf("author's list = %+v, want only their own link", list)
	}

	// An author, who is not the release's owner, cannot turn off another's link.
	if status, raw := opsJSON(t, app, http.MethodDelete, base+"/"+byEditor.ID.String(), author.token, nil); status != http.StatusNotFound {
		t.Fatalf("author revokes the editor's link = %d %s, want 404", status, raw)
	}
	// An entry link cannot be revoked through the release route.
	if status, raw := opsJSON(t, app, http.MethodDelete, base+"/"+entryLink.ID.String(), editor.token, nil); status != http.StatusNotFound {
		t.Fatalf("revoke an entry link through the release = %d %s, want 404", status, raw)
	}
	if status, raw := openReleaseLink(t, app, byEditor.Token); status != http.StatusOK {
		t.Fatalf("open before revoking = %d %s", status, raw)
	}

	for _, c := range []struct {
		caller opsCaller
		link   releaseLinkResponse
	}{{author, byAuthor}, {editor, byEditor}} {
		revoked := decodeData[previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodDelete, base+"/"+c.link.ID.String(), c.caller.token, nil)))
		if revoked.Status != "revoked" || revoked.RevokedAt == nil {
			t.Fatalf("revoked link = %+v", revoked)
		}
		if status, raw := openReleaseLink(t, app, c.link.Token); status != http.StatusGone {
			t.Fatalf("open a revoked release link = %d %s, want 410", status, raw)
		}
	}
	list = decodeData[[]previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet, base, editor.token, nil)))
	if len(list) != 2 || list[0].Status != "revoked" || list[1].Status != "revoked" {
		t.Fatalf("list after revoking = %+v", list)
	}
	if status, raw := opsJSON(t, app, http.MethodGet, "/api/v1/admin/releases/"+uuid.NewString()+"/preview-links", editor.token, nil); status != http.StatusNotFound {
		t.Fatalf("list links of an unknown release = %d %s, want 404", status, raw)
	}
}

func TestReleasePreviewLinksPageByOffset(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	entry := createReleaseEntry(t, pool, editorUser, "post", "paged-links-"+uuid.NewString()[:8], "Paged links")
	release := releaseByPOST(t, app, editor.token, "Paged links release")
	addToRelease(t, app, editor.token, release.ID, entry.ID, http.StatusOK)
	if _, err := pool.Exec(t.Context(), `INSERT INTO preview_links (id, release_id, token_hash, created_by, created_at, expires_at)
		SELECT ('00000000-0000-4000-8000-' || lpad(to_hex(n), 12, '0'))::uuid,
			$1, decode(lpad(to_hex(n), 64, '0'), 'hex'), $2,
			'2026-01-01 00:00:00+00'::timestamptz + n * interval '1 minute', now() + interval '7 days'
		FROM generate_series(1, 101) AS n`, release.ID, editor.id); err != nil {
		t.Fatalf("seed preview links: %v", err)
	}

	base := "/api/v1/admin/releases/" + release.ID.String() + "/preview-links"
	get := func(query string) []previews.Link {
		t.Helper()
		return decodeData[[]previews.Link](t, mustStatus(t, http.StatusOK)(opsJSON(t, app, http.MethodGet, base+"?"+query, editor.token, nil)))
	}
	if first := get("limit=500"); len(first) != 100 {
		t.Fatalf("limit=500 returned %d links, want the clamped page of 100", len(first))
	}
	oldest := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	second := get("limit=100&offset=100")
	if len(second) != 1 || second[0].ID != oldest || second[0].Status != "active" {
		t.Fatalf("offset page returned %d links, want only the oldest active one", len(second))
	}
	if status, raw := opsJSON(t, app, http.MethodGet, base+"?offset=-1", editor.token, nil); status != http.StatusBadRequest {
		t.Fatalf("offset=-1 = %d %s, want 400", status, raw)
	}
}

// mustStatus returns a function that fails the test unless a response has the
// wanted status, and otherwise passes the body on.
func mustStatus(t *testing.T, want int) func(int, []byte) []byte {
	t.Helper()
	return func(status int, raw []byte) []byte {
		t.Helper()
		if status != want {
			t.Fatalf("status = %d %s, want %d", status, raw, want)
		}
		return raw
	}
}

func TestReleasePinnedFirstPublicationKeepsNewerContentAsDraft(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})

	entry := createReleaseEntry(t, pool, editorUser, "post", "first-pin-"+uuid.NewString()[:8], "Pinned title")
	release := releaseByPOST(t, app, editor.token, "First publication")
	addToRelease(t, app, editor.token, release.ID, entry.ID, http.StatusOK)
	saveTitle(t, store, entry, "Newer title", editorUser)
	chooseVersion(t, app, editor.token, release.ID, entry.ID, "pinned", http.StatusOK)

	if status, raw := opsJSON(t, app, http.MethodPost, "/api/v1/admin/releases/"+release.ID.String()+"/publish", editor.token, nil); status != http.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	var liveTitle, status string
	if err := pool.QueryRow(t.Context(), `SELECT title, status FROM entries WHERE id = $1`, entry.ID).Scan(&liveTitle, &status); err != nil {
		t.Fatal(err)
	}
	if liveTitle != "Pinned title" || status != "published" {
		t.Fatalf("live = %q %s, want the pinned title, published", liveTitle, status)
	}
	working, err := store.GetForEdit(t.Context(), entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !working.HasDraft || working.Title != "Newer title" {
		t.Fatalf("working draft = %v %q, want the newer title kept", working.HasDraft, working.Title)
	}
}

func TestReleaseCompareChecksAccessBeforeMembership(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, _ := releaseUser(t, pool, auth.RoleEditor)
	author, authorUser := releaseUser(t, pool, auth.RoleAuthor)
	_, otherUser := releaseUser(t, pool, auth.RoleAuthor)
	suffix := uuid.NewString()[:8]

	inRelease := createReleaseEntry(t, pool, otherUser, "post", "member-"+suffix, "In")
	outside := createReleaseEntry(t, pool, otherUser, "post", "outside-"+suffix, "Out")
	mine := createReleaseEntry(t, pool, authorUser, "post", "mine-"+suffix, "Mine")
	release := releaseByPOST(t, app, editor.token, "Membership release")
	addToRelease(t, app, editor.token, release.ID, inRelease.ID, http.StatusOK)

	for name, id := range map[string]uuid.UUID{"member": inRelease.ID, "non-member": outside.ID} {
		if status, raw := opsJSON(t, app, http.MethodGet, releaseEntryURL(release.ID, id, "/compare"), author.token, nil); status != http.StatusForbidden {
			t.Fatalf("compare of another author's %s entry = %d %s, want 403 either way", name, status, raw)
		}
	}
	if status, raw := opsJSON(t, app, http.MethodGet, releaseEntryURL(release.ID, mine.ID, "/compare"), author.token, nil); status != http.StatusNotFound {
		t.Fatalf("compare of an own entry outside the release = %d %s, want 404", status, raw)
	}
}

func TestReleaseCompareReportsExcerptAndBodyChanges(t *testing.T) {
	app, pool, _ := releaseApp(t)
	editor, editorUser := releaseUser(t, pool, auth.RoleEditor)
	store := content.NewStore(pool, &testdb.Notifier{})

	page := createReleaseEntry(t, pool, editorUser, "page", "body-"+uuid.NewString()[:8], "Same title")
	page, err := store.SetStatus(t.Context(), page.ID, "published")
	if err != nil {
		t.Fatal(err)
	}
	excerpt := "Same excerpt"
	save := func(body, excerpt string) {
		t.Helper()
		in := content.Input{Type: page.Type, Slug: page.Slug, Lang: "en", Title: "Same title", Excerpt: &excerpt,
			Body: json.RawMessage(`[{"_type":"block","children":[{"_type":"span","text":"` + body + `"}]}]`)}
		if _, err := store.Save(t.Context(), page.ID, in, editorUser, content.SaveOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	save("First body", excerpt)
	release := releaseByPOST(t, app, editor.token, "Body release")
	addToRelease(t, app, editor.token, release.ID, page.ID, http.StatusOK)
	if cmp := compareEntry(t, app, editor.token, release.ID, page.ID); cmp.TitleChanged || cmp.ExcerptChanged || cmp.BodyChanged {
		t.Fatalf("compare before any change = %+v, want nothing changed", cmp)
	}

	save("Second body", excerpt)
	cmp := compareEntry(t, app, editor.token, release.ID, page.ID)
	if cmp.TitleChanged || cmp.ExcerptChanged || !cmp.BodyChanged || !cmp.ChangedSincePin {
		t.Fatalf("compare after a body-only change = %+v, want only the body changed", cmp)
	}

	save("Second body", "Other excerpt")
	cmp = compareEntry(t, app, editor.token, release.ID, page.ID)
	if cmp.TitleChanged || !cmp.ExcerptChanged || !cmp.BodyChanged {
		t.Fatalf("compare after an excerpt change = %+v, want excerpt and body changed", cmp)
	}
}

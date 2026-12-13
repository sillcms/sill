package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/media"
	"gocms/api/internal/testdb"
)

// TestMediaUseCountsFollowEntryWrites saves entries through the API and checks
// the library's use counts, unused filter and sort, and that usage still sees
// a saved draft.
func TestMediaUseCountsFollowEntryWrites(t *testing.T) {
	app, pool, _ := mediaApp(t)
	editor := roleToken(t, pool, "editor")
	a := uploadedItem(t)(upload(t, app, editor, "a.png", opaquePNG(t)))
	b := uploadedItem(t)(upload(t, app, editor, "b.png", largerPNG(t)))
	if _, err := pool.Exec(t.Context(), `UPDATE media SET created_at=created_at-interval '1 hour' WHERE id=$1`, a.ID); err != nil {
		t.Fatal(err)
	}

	list := func(query string) []media.ListItem {
		t.Helper()
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?"+query, editor, "")
		if code != http.StatusOK {
			t.Fatalf("list %s = %d %s", query, code, raw)
		}
		var page struct {
			Data []media.ListItem `json:"data"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		return page.Data
	}
	counts := func() map[uuid.UUID]int {
		t.Helper()
		out := map[uuid.UUID]int{}
		for _, it := range list("") {
			out[it.ID] = it.UseCount
		}
		return out
	}
	names := func(query string) []string {
		t.Helper()
		out := []string{}
		for _, it := range list(query) {
			out = append(out, it.Filename)
		}
		return out
	}
	body := func(src string) []map[string]any {
		return []map[string]any{{"_type": "image", "src": src, "alt": "", "width": 8, "height": 6}}
	}
	create := func(in map[string]any) (uuid.UUID, int) {
		t.Helper()
		status, raw := sendJSON(t, app, http.MethodPost, "/api/v1/admin/entries", editor, in, "")
		if status != fiber.StatusCreated {
			t.Fatalf("create %v = %d %s", in["slug"], status, raw)
		}
		var created struct {
			Data struct {
				ID      uuid.UUID `json:"id"`
				Version int       `json:"version"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		return created.Data.ID, created.Data.Version
	}
	save := func(id uuid.UUID, version int, in map[string]any) {
		t.Helper()
		status, raw := sendJSON(t, app, http.MethodPut, "/api/v1/admin/entries/"+id.String(), editor, in, strconv.Quote(strconv.Itoa(version)))
		if status != fiber.StatusOK {
			t.Fatalf("save %s = %d %s", id, status, raw)
		}
	}

	create(map[string]any{"type": "post", "slug": "cover-post", "lang": "en", "title": "Cover post", "cover_media_id": a.ID})
	page := map[string]any{"type": "page", "slug": "body-page", "lang": "en", "title": "Body page", "body": body(a.URL)}
	pageID, pageVersion := create(page)
	if got := counts(); got[a.ID] != 2 || got[b.ID] != 0 {
		t.Fatalf("use counts = a %d, b %d; want 2 and 0", got[a.ID], got[b.ID])
	}
	if got := names("unused=true"); !slices.Equal(got, []string{"b.png"}) {
		t.Fatalf("unused = %v, want only b.png", got)
	}

	page["body"] = []map[string]any{}
	save(pageID, pageVersion, page)
	if got := counts()[a.ID]; got != 1 {
		t.Fatalf("a use count after removing it from the page = %d, want 1", got)
	}

	// A saved edit of a live post is a draft; usage lists it as before.
	live := map[string]any{"type": "post", "slug": "live-post", "lang": "en", "title": "Live post"}
	liveID, _ := create(live)
	status, raw := sendJSON(t, app, http.MethodPost, "/api/v1/admin/entries/"+liveID.String()+"/status", editor, map[string]any{"status": "published"}, "")
	if status != fiber.StatusOK {
		t.Fatalf("publish = %d %s", status, raw)
	}
	var published struct {
		Data struct {
			Version int `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &published); err != nil {
		t.Fatal(err)
	}
	live["body"] = body(b.URL)
	save(liveID, published.Data.Version, live)
	var liveBody string
	if err := pool.QueryRow(t.Context(), `SELECT body::text FROM entries WHERE id=$1`, liveID).Scan(&liveBody); err != nil {
		t.Fatal(err)
	}
	if liveBody != "[]" {
		t.Fatalf("live body = %s, want the edit kept in the draft", liveBody)
	}
	code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media/"+b.ID.String()+"/usage", editor, "")
	if code != http.StatusOK {
		t.Fatalf("usage = %d %s", code, raw)
	}
	var usage media.Usage
	if err := json.Unmarshal(raw, &usage); err != nil {
		t.Fatal(err)
	}
	if len(usage.Uses) != 1 || usage.Uses[0].EntryID != liveID || usage.Uses[0].Slot != "body" {
		t.Fatalf("b usage = %+v, want the live post's draft in the body", usage.Uses)
	}
	if got := counts()[b.ID]; got != 1 {
		t.Fatalf("b use count with a draft use = %d, want 1", got)
	}

	if got := names("sort=name"); !slices.Equal(got, []string{"a.png", "b.png"}) {
		t.Errorf("sort=name = %v", got)
	}
	if got := names("sort=size"); !slices.Equal(got, []string{"b.png", "a.png"}) {
		t.Errorf("sort=size = %v, want the larger b.png first", got)
	}
	if got := names("sort=oldest"); !slices.Equal(got, []string{"a.png", "b.png"}) {
		t.Errorf("sort=oldest = %v", got)
	}
	if got := names(""); !slices.Equal(got, []string{"b.png", "a.png"}) {
		t.Errorf("default sort = %v, want newest first", got)
	}
	for query, field := range map[string]string{"sort=bogus": "sort", "unused=maybe": "unused"} {
		code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media?"+query, editor, "")
		var problem struct {
			Errors []struct {
				Field string `json:"field"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(raw, &problem); err != nil {
			t.Fatal(err)
		}
		if code != http.StatusUnprocessableEntity || len(problem.Errors) != 1 || problem.Errors[0].Field != field {
			t.Errorf("list %s = %d %s, want 422 on %s", query, code, raw, field)
		}
	}

	// A token scoped to media sees the count but no entry in usage.
	mediaOnly := scopedOAuthToken(t, pool, testdb.User(t, pool, "editor"), auth.RoleEditor, auth.CapMediaUpload)
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media", mediaOnly, "")
	if code != http.StatusOK {
		t.Fatalf("media-only list = %d %s", code, raw)
	}
	var scoped struct {
		Data []media.ListItem `json:"data"`
	}
	if err := json.Unmarshal(raw, &scoped); err != nil {
		t.Fatal(err)
	}
	for _, it := range scoped.Data {
		if it.ID == a.ID && it.UseCount != 1 {
			t.Errorf("media-only a use count = %d, want 1", it.UseCount)
		}
	}
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media/"+a.ID.String()+"/usage", mediaOnly, "")
	if code != http.StatusOK {
		t.Fatalf("media-only usage = %d %s", code, raw)
	}
	if err := json.Unmarshal(raw, &usage); err != nil {
		t.Fatal(err)
	}
	if len(usage.Uses) != 0 || usage.Hidden != 1 {
		t.Errorf("media-only usage = %+v hidden %d, want no entries and 1 hidden", usage.Uses, usage.Hidden)
	}
}

// largerPNG encodes a noisy image, which compresses worse than opaquePNG's
// flat one, so the two files differ in size.
func largerPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x*37 ^ y*91), G: uint8(x*y + 13), B: uint8(x*5 + y*29), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sendJSON sends body as JSON with an If-Match header when ifMatch is set.
func sendJSON(t *testing.T, app *fiber.App, method, path, token string, body any, ifMatch string) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/testdb"
)

func TestPublicEntriesCarryExcerptAndCover(t *testing.T) {
	app, pool := testApp(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	editor, err := auth.NewStore(pool).CreateUser(ctx, uuid.NewString()+"@example.test", "Editor", auth.RoleEditor)
	if err != nil {
		t.Fatal(err)
	}
	cover := uuid.New()
	key := "cover/" + cover.String() + ".png"
	if _, err := pool.Exec(ctx, `INSERT INTO media (id, storage_key, filename, mime, size, sha256, width, height, alt, blurhash, dominant_color, focal_x, focal_y)
		VALUES ($1, $2, 'c.png', 'image/png', 1, 'a1b2c3d4e5f60718', 1200, 630, 'A lake', 'LEHV6nWB2yk8pyo0adR*.7kCMdnj', '#336699', 0.25, 0.75)`, cover, key); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO media_translations (media_id, lang, alt) VALUES ($1, 'de', 'Ein See')`, cover); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM media WHERE id = $1`, cover) })

	store := content.NewStore(pool, &testdb.Notifier{})
	publish := func(lang string, coverID *uuid.UUID, excerpt string) content.Entry {
		t.Helper()
		e, err := store.Create(ctx, content.Input{
			Type: "post", Slug: termSlug("cover"), Lang: lang, Title: "Cover",
			CoverMediaID: content.OptionalID{Set: true, ID: coverID}, Excerpt: &excerpt,
		}, &editor)
		if err != nil {
			t.Fatalf("create %s entry: %v", lang, err)
		}
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM entries WHERE id = $1`, e.ID) })
		if _, err := store.SetStatus(ctx, e.ID, "published"); err != nil {
			t.Fatalf("publish %s entry: %v", lang, err)
		}
		return e
	}
	withCover := publish("en", &cover, "A short summary")
	plain := publish("en", nil, "")
	german := publish("de", &cover, "Kurz")

	type publicCover struct {
		ID     uuid.UUID `json:"id"`
		URL    string    `json:"url"`
		Width  int       `json:"width"`
		Height int       `json:"height"`
		Alt    string    `json:"alt"`

		Blurhash      string  `json:"blurhash"`
		DominantColor string  `json:"dominant_color"`
		FocalX        float64 `json:"focal_x"`
		FocalY        float64 `json:"focal_y"`
		Version       string  `json:"version"`
	}
	type entry struct {
		ID      uuid.UUID       `json:"id"`
		Excerpt *string         `json:"excerpt"`
		Cover   json.RawMessage `json:"cover"`
	}
	wantURL := "https://example.test/media/" + key
	check := func(where string, got entry, excerpt, alt string) {
		t.Helper()
		if got.Excerpt == nil || *got.Excerpt != excerpt {
			t.Errorf("%s excerpt = %v, want %q", where, got.Excerpt, excerpt)
		}
		if alt == "" {
			if string(got.Cover) != "null" {
				t.Errorf("%s cover = %s, want null", where, got.Cover)
			}
			return
		}
		var c publicCover
		if err := json.Unmarshal(got.Cover, &c); err != nil {
			t.Fatal(err)
		}
		if c.ID != cover || c.URL != wantURL || c.Width != 1200 || c.Height != 630 || c.Alt != alt ||
			c.Blurhash != "LEHV6nWB2yk8pyo0adR*.7kCMdnj" || c.DominantColor != "#336699" || c.FocalX != 0.25 || c.FocalY != 0.75 || c.Version != "a1b2c3d4" {
			t.Errorf("%s cover = %+v, want %s at %s with alt %q", where, c, cover, wantURL, alt)
		}
	}

	for _, tc := range []struct {
		e            content.Entry
		excerpt, alt string
	}{
		{withCover, "A short summary", "A lake"},
		{plain, "", ""},
		{german, "Kurz", "Ein See"},
	} {
		status, raw := apiRequest(t, app, http.MethodGet, "/api/public/v1/entries/post/"+tc.e.Lang+"/"+tc.e.Slug, "", nil)
		if status != fiber.StatusOK {
			t.Fatalf("detail status = %d body %s", status, raw)
		}
		var detail struct{ Data entry }
		if err := json.Unmarshal(raw, &detail); err != nil {
			t.Fatal(err)
		}
		check("detail "+tc.e.Slug, detail.Data, tc.excerpt, tc.alt)

		status, raw = apiRequest(t, app, http.MethodGet, "/api/public/v1/entries?type=post&limit=100&lang="+tc.e.Lang, "", nil)
		if status != fiber.StatusOK {
			t.Fatalf("list status = %d body %s", status, raw)
		}
		var list struct{ Data []entry }
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range list.Data {
			if item.ID == tc.e.ID {
				found = true
				check("list "+tc.e.Slug, item, tc.excerpt, tc.alt)
			}
		}
		if !found {
			t.Errorf("list for %s lacks %s", tc.e.Lang, tc.e.Slug)
		}
	}
}

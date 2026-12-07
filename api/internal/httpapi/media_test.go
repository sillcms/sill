package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func mediaApp(t *testing.T) (*fiber.App, *pgxpool.Pool, *storage.Local) {
	t.Helper()
	pool := testdb.Open(t)
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := httpapi.New(httpapi.Deps{
		Pool:          pool,
		Store:         content.NewStore(pool, testNotifier{}),
		Auth:          auth.NewStore(pool),
		Media:         media.NewStore(pool, driver, testNotifier{}),
		MediaMaxBytes: 64 << 10,
		PublicToken:   publicToken,
	})
	return app, pool, driver
}

func roleToken(t *testing.T, pool *pgxpool.Pool, role string) string {
	t.Helper()
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, role), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func upload(t *testing.T, app *fiber.App, token, filename string, data []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = w.WriteField("alt", "a picture")
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/media", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMediaAPI(t *testing.T) {
	app, pool, driver := mediaApp(t)
	author := roleToken(t, pool, "author")
	other := roleToken(t, pool, "author")
	editor := roleToken(t, pool, "editor")
	contributor := roleToken(t, pool, "contributor")

	if code, _ := upload(t, app, contributor, "a.png", pngBytes(t)); code != http.StatusForbidden {
		t.Fatalf("contributor upload = %d, want 403", code)
	}
	if code, _ := upload(t, app, author, "a.png", []byte("<!doctype html><script>alert(1)</script>")); code != http.StatusUnprocessableEntity {
		t.Fatalf("html named png = %d, want 422", code)
	}
	if code, _ := upload(t, app, author, "a.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)); code != http.StatusUnprocessableEntity {
		t.Fatalf("svg = %d, want 422", code)
	}
	if code, _ := upload(t, app, author, "big.png", append(pngBytes(t), make([]byte, 70<<10)...)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize = %d, want 413", code)
	}

	code, raw := upload(t, app, author, "../../evil name.png", pngBytes(t))
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %s", code, raw)
	}
	var created struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	item := created.Data
	if item.MIME != "image/png" || item.Width == nil || *item.Width != 3 || *item.Height != 2 || item.Alt != "a picture" {
		t.Fatalf("unexpected item: %+v", item)
	}
	key, ok := strings.CutPrefix(item.URL, "/media/")
	if !ok || key == "" || strings.Contains(key, "evil") || strings.Contains(key, "..") {
		t.Fatalf("storage key must be server generated: %q", item.URL)
	}
	if r, err := driver.Open(t.Context(), key); err != nil {
		t.Fatalf("stored file missing: %v", err)
	} else {
		_ = r.Close()
	}

	path := "/api/v1/admin/media/" + item.ID.String()
	if code, _ := request(t, app, http.MethodPatch, path, other, `{"alt":"x"}`); code != http.StatusForbidden {
		t.Fatalf("other author patch = %d, want 403", code)
	}
	if code, _ := request(t, app, http.MethodDelete, path, other, ""); code != http.StatusForbidden {
		t.Fatalf("other author delete = %d, want 403", code)
	}
	if code, _ := request(t, app, http.MethodPatch, path, editor, `{"alt":"new alt"}`); code != http.StatusOK {
		t.Fatalf("editor patch = %d, want 200", code)
	}
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media", author, "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte("new alt")) {
		t.Fatalf("list = %d %s", code, raw)
	}
	if code, _ := request(t, app, http.MethodDelete, path, author, ""); code != http.StatusNoContent {
		t.Fatalf("owner delete = %d, want 204", code)
	}
	if _, err := driver.Open(t.Context(), key); err == nil {
		t.Fatal("file should be deleted with its row")
	}
}

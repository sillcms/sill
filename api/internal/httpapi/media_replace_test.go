package httpapi_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func replaceFile(t *testing.T, app *fiber.App, token, id, filename string, data []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/media/"+id+"/file", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func sizedPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReplaceMediaFile(t *testing.T) {
	app, pool, driver := mediaApp(t)
	author := roleToken(t, pool, "author")
	other := roleToken(t, pool, "author")

	code, raw := upload(t, app, author, "a.png", sizedPNG(t, 8, 6))
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %s", code, raw)
	}
	var created struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	old := created.Data
	id := old.ID.String()

	if code, raw := replaceFile(t, app, other, id, "b.png", sizedPNG(t, 12, 9)); code != http.StatusForbidden {
		t.Fatalf("another author's replace = %d %s, want 403", code, raw)
	}
	if code, raw := replaceFile(t, app, author, id, "b.pdf", []byte("%PDF-1.4\n%%EOF\n")); code != http.StatusUnprocessableEntity {
		t.Fatalf("image replaced with a PDF = %d %s, want 422", code, raw)
	}

	newBytes := sizedPNG(t, 12, 9)
	code, raw = replaceFile(t, app, author, id, "b.png", newBytes)
	if code != http.StatusOK {
		t.Fatalf("replace = %d %s, want 200", code, raw)
	}
	var replaced struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &replaced); err != nil {
		t.Fatal(err)
	}
	got := replaced.Data
	if got.ID != old.ID || got.Width == nil || *got.Width != 12 || got.URL == old.URL || got.Alt != old.Alt || got.Caption != old.Caption {
		t.Fatalf("replace = %+v, want same id and text, width 12 and a new url", got)
	}
	if _, err := driver.Open(t.Context(), strings.TrimPrefix(old.URL, "/media/")); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("old object open err = %v, want not found", err)
	}
	r, err := driver.Open(t.Context(), strings.TrimPrefix(got.URL, "/media/"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	stored, _ := io.ReadAll(r)
	config, _, err := image.DecodeConfig(bytes.NewReader(stored))
	if err != nil || config.Width != 12 || config.Height != 9 {
		t.Fatalf("stored new object is %d×%d (%v), want 12×9", config.Width, config.Height, err)
	}
}

// A token scoped to media:manage_any alone may replace a file, as it may edit
// the file's text: the route takes either media capability and the store
// checks ownership.
func TestReplaceMediaFileWithManageAnyScope(t *testing.T) {
	app, pool, _ := mediaApp(t)
	code, raw := upload(t, app, roleToken(t, pool, "author"), "a.png", sizedPNG(t, 8, 6))
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %s", code, raw)
	}
	var created struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	token := scopedToken(t, pool, testdb.User(t, pool, "editor"), auth.CapMediaManageAny)
	if code, raw := replaceFile(t, app, token, created.Data.ID.String(), "b.png", sizedPNG(t, 12, 9)); code != http.StatusOK {
		t.Fatalf("replace with a media:manage_any token = %d %s, want 200", code, raw)
	}
}

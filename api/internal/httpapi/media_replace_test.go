package httpapi_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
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
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func sizedPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMediaReplaceRoute(t *testing.T) {
	app, pool, _ := mediaApp(t)
	owner := roleToken(t, pool, "author")
	status, body := upload(t, app, owner, "a.png", sizedPNG(t, 8, 6))
	if status != http.StatusCreated {
		t.Fatalf("upload = %d %s", status, body)
	}
	var created struct {
		Data struct {
			ID     string `json:"id"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	id := created.Data.ID

	for _, tc := range []struct {
		name   string
		token  string
		id     string
		file   []byte
		status int
		text   string
	}{
		{"no session", "", id, sizedPNG(t, 12, 6), http.StatusUnauthorized, ""},
		{"author of another upload", roleToken(t, pool, "author"), id, sizedPNG(t, 12, 6), http.StatusForbidden, ""},
		{"contributor", roleToken(t, pool, "contributor"), id, sizedPNG(t, 12, 6), http.StatusForbidden, ""},
		{"another type", owner, id, []byte("%PDF-1.4\nnot an image"), http.StatusUnprocessableEntity, "Replacement must be the same file type as the original (image/png)"},
		{"unknown id", owner, "00000000-0000-4000-8000-000000000001", sizedPNG(t, 12, 6), http.StatusNotFound, ""},
		{"over the limit", owner, id, bytes.Repeat([]byte{1}, 65<<10), http.StatusRequestEntityTooLarge, "file is too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := replaceFile(t, app, tc.token, tc.id, "b.png", tc.file)
			if status != tc.status || !strings.Contains(string(body), tc.text) {
				t.Fatalf("replace = %d %s, want %d with %q", status, body, tc.status, tc.text)
			}
		})
	}

	status, body = replaceFile(t, app, owner, id, "b.png", sizedPNG(t, 12, 6))
	if status != http.StatusOK {
		t.Fatalf("owner replace = %d %s, want 200", status, body)
	}
	var replaced struct {
		Data struct {
			ID     string `json:"id"`
			URL    string `json:"url"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &replaced); err != nil {
		t.Fatal(err)
	}
	if replaced.Data.ID != id || replaced.Data.URL != created.Data.URL || replaced.Data.Width != 12 || replaced.Data.Height != 6 || replaced.Data.SHA256 == created.Data.SHA256 {
		t.Fatalf("replaced = %+v, created = %+v", replaced.Data, created.Data)
	}
}

// The first request has sent only a part of its file when the second one, which
// starts later, replaces the same file.
func TestReplaceIsRefusedWhenAnotherOneFinishesDuringItsUpload(t *testing.T) {
	app, _ := newApp(t, withUploads(t, 10<<20))
	status, body := upload(t, app, adminToken, "a.png", sizedPNG(t, 8, 6))
	if status != http.StatusCreated {
		t.Fatalf("upload = %d %s", status, body)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/media/" + created.Data.ID

	conn, _ := pipeConn(t, app)
	// The bytes after the image are more than the server reads ahead of the handler.
	start, end := filePart(0)+string(sizedPNG(t, 12, 6))+strings.Repeat("a", 100_000), "\r\n--x--\r\n"
	conn.send(t, requestHead(http.MethodPut, path+"/file", adminToken, multipartType, fmt.Sprintf("Content-Length: %d", len(start+end))))
	conn.send(t, start) // returns once the handler is reading the body
	if status, body := replaceFile(t, app, adminToken, created.Data.ID, "b.png", sizedPNG(t, 16, 6)); status != http.StatusOK {
		t.Fatalf("second replace = %d %s, want 200", status, body)
	}
	conn.send(t, end)
	if resp, body := conn.answer(t); resp.StatusCode != http.StatusConflict || !strings.Contains(body, "the file changed while it was being replaced") {
		t.Errorf("first replace = %d %s, want 409: another one replaced the file during its upload", resp.StatusCode, body)
	}

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(resp.Body); !strings.Contains(string(body), `"width":16`) {
		t.Errorf("file = %s, want the second replacement, 16 pixels wide", body)
	}
}

func TestReplacedBodyImageTakesTheNewSize(t *testing.T) {
	app, pool, _ := mediaApp(t)
	owner := roleToken(t, pool, "author")
	status, body := upload(t, app, owner, "a.png", sizedPNG(t, 8, 6))
	if status != http.StatusCreated {
		t.Fatalf("upload = %d %s", status, body)
	}
	var created struct {
		Data struct {
			ID     string `json:"id"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	lang := "x" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix, is_default) VALUES ($1, $1, false)`, lang); err != nil {
		t.Fatal(err)
	}
	entryBody := `[{"_type":"image","src":"` + created.Data.URL + `","alt":"x","width":8,"height":6}]`
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title, body, seo, published_at)
		VALUES ($1, 'post', 'replaced-body', $2, $3, 'published', 'T', $4::jsonb, '{}'::jsonb, $5)`,
		uuid.New(), lang, uuid.New(), entryBody, time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, []byte) {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	decode := func(raw []byte) map[string]any {
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if status, body = replaceFile(t, app, owner, created.Data.ID, "b.png", sizedPNG(t, 12, 6)); status != http.StatusOK {
		t.Fatalf("replace = %d %s", status, body)
	}
	var replaced struct {
		Data struct {
			SHA256 string `json:"sha256"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &replaced); err != nil {
		t.Fatal(err)
	}
	// The version in resized image URLs follows the bytes, so a replace
	// gives every copy a new address.
	wantVersion := replaced.Data.SHA256[:8]
	if wantVersion == created.Data.SHA256[:8] {
		t.Fatalf("replace kept sha256 %s", wantVersion)
	}

	check := func(name string, image map[string]any) {
		t.Helper()
		if image["width"] != float64(12) || image["height"] != float64(6) {
			t.Fatalf("%s image size = %v x %v, want 12 x 6", name, image["width"], image["height"])
		}
		if image["version"] != wantVersion {
			t.Fatalf("%s image version = %v, want %s", name, image["version"], wantVersion)
		}
	}
	status, raw := get("/api/public/v1/entries/post/" + lang + "/replaced-body")
	if status != http.StatusOK {
		t.Fatalf("detail = %d %s", status, raw)
	}
	check("detail", decode(raw)["data"].(map[string]any)["body"].([]any)[0].(map[string]any))
	status, raw = get("/api/public/v1/entries?resolve_media=true&lang=" + lang)
	if status != http.StatusOK {
		t.Fatalf("list = %d %s", status, raw)
	}
	found := false
	for _, item := range decode(raw)["data"].([]any) {
		if item.(map[string]any)["slug"] == "replaced-body" {
			found = true
			check("list", item.(map[string]any)["body"].([]any)[0].(map[string]any))
		}
	}
	if !found {
		t.Fatalf("list has no replaced-body entry: %s", raw)
	}
}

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
	defer resp.Body.Close()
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

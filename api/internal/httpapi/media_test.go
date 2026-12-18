package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/idempotency"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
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
		Store:         content.NewStore(pool, &testdb.Notifier{}),
		Auth:          auth.NewStore(pool),
		Media:         media.NewStore(pool, driver, &testdb.Notifier{}, testdb.Jobs(t, pool)),
		Terms:         terms.NewStore(pool, &testdb.Notifier{}),
		MediaMaxBytes: 64 << 10,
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
	return uploadWithText(t, app, token, filename, data, "a picture", "a default caption")
}

func uploadWithText(t *testing.T, app *fiber.App, token, filename string, data []byte, alt, caption string) (int, []byte) {
	t.Helper()
	return uploadWithMultipart(t, app, token, filename, data, alt, caption, "", "")
}

func uploadWithMultipart(t *testing.T, app *fiber.App, token, filename string, data []byte, alt, caption, boundary, key string) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if boundary != "" {
		if err := w.SetBoundary(boundary); err != nil {
			t.Fatal(err)
		}
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = w.WriteField("alt", alt)
	_ = w.WriteField("caption", caption)
	_ = w.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/media", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		req.Header.Set(idempotency.Header, key)
	}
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

func TestMediaIdempotentRetryIgnoresMultipartBoundary(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	data := pngBytes(t)

	status, first := uploadWithMultipart(t, app, author, "retry.png", data, "retry alt", "retry caption", "first-upload-boundary", "media-retry")
	if status != http.StatusCreated {
		t.Fatalf("first upload = %d %s, want 201", status, first)
	}
	status, second := uploadWithMultipart(t, app, author, "retry.png", data, "retry alt", "retry caption", "second-upload-boundary", "media-retry")
	if status != http.StatusCreated {
		t.Fatalf("retried upload = %d %s, want the stored 201 response", status, second)
	}
	if string(second) != string(first) {
		t.Fatalf("retried upload body = %s, want stored response %s", second, first)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media`).Scan(&rows); err != nil {
		t.Fatalf("count media: %v", err)
	}
	if rows != 1 {
		t.Fatalf("media rows = %d, want 1", rows)
	}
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
	if item.MIME != "image/png" || item.Width == nil || *item.Width != 3 || *item.Height != 2 || item.Alt != "a picture" || item.Caption != "a default caption" {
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
	if code != http.StatusOK || !bytes.Contains(raw, []byte("new alt")) || !bytes.Contains(raw, []byte("a default caption")) {
		t.Fatalf("list = %d %s", code, raw)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code,url_prefix,is_default) VALUES ('de','de',false) ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert de language: %v", err)
	}
	translationPath := path + "/translations/de"
	if code, _ := request(t, app, http.MethodPut, translationPath, other, `{"alt":"deutsches Alt","caption":"deutsche Bildunterschrift"}`); code != http.StatusForbidden {
		t.Fatalf("other author translation put = %d, want 403", code)
	}
	code, raw = request(t, app, http.MethodPut, translationPath, editor, `{"alt":"deutsches Alt","caption":"deutsche Bildunterschrift"}`)
	if code != http.StatusOK {
		t.Fatalf("editor translation put = %d %s, want 200", code, raw)
	}
	var translation struct {
		Data media.Text `json:"data"`
	}
	if err := json.Unmarshal(raw, &translation); err != nil {
		t.Fatal(err)
	}
	if translation.Data.Alt != "deutsches Alt" || translation.Data.Caption != "deutsche Bildunterschrift" || translation.Data.Lang != "de" {
		t.Fatalf("translation put response = %+v", translation.Data)
	}
	code, raw = request(t, app, http.MethodGet, translationPath, author, "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte("deutsches Alt")) {
		t.Fatalf("translation get = %d %s", code, raw)
	}
	var translationGet struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &translationGet); err != nil {
		t.Fatalf("decode translation get: %v", err)
	}
	if translationGet.Data["alt_fallback"] != false || translationGet.Data["caption_fallback"] != false {
		t.Fatalf("translated text fallback flags = %v", translationGet.Data)
	}
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media?lang=de", author, "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte("deutsche Bildunterschrift")) {
		t.Fatalf("localized list = %d %s", code, raw)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code,url_prefix,is_default) VALUES ('fr','fr',false) ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert fr language: %v", err)
	}
	code, raw = request(t, app, http.MethodGet, path+"/translations/fr", author, "")
	if code != http.StatusOK || !bytes.Contains(raw, []byte("new alt")) || !bytes.Contains(raw, []byte("a default caption")) {
		t.Fatalf("fallback translation get = %d %s", code, raw)
	}
	translationGet.Data = nil
	if err := json.Unmarshal(raw, &translationGet); err != nil {
		t.Fatalf("decode fallback translation get: %v", err)
	}
	if translationGet.Data["alt_fallback"] != true || translationGet.Data["caption_fallback"] != true {
		t.Fatalf("fallback text flags = %v", translationGet.Data)
	}
	if code, _ := request(t, app, http.MethodDelete, path, author, ""); code != http.StatusNoContent {
		t.Fatalf("owner delete = %d, want 204", code)
	}
	purge := media.NewPurgeWorker(pool, driver, &testdb.Notifier{})
	for _, args := range testdb.QueuedArgs[media.PurgeDeletedArgs](t, pool, "purge_deleted_media") {
		if err := purge.Work(t.Context(), &river.Job[media.PurgeDeletedArgs]{Args: args}); err != nil {
			t.Fatalf("purge deleted media: %v", err)
		}
	}
	if _, err := driver.Open(t.Context(), key); err == nil {
		t.Fatal("file should be deleted with its row")
	}
}

func TestMediaListSearch(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	ids := map[string]string{}
	for _, u := range []struct{ name, alt, caption string }{
		{"harbour.png", "boats at dawn", ""},
		{"forest.png", "tall pines", "taken in autumn"},
		{"done.png", "100%_done", ""},
	} {
		code, raw := uploadWithText(t, app, author, u.name, pngBytes(t), u.alt, u.caption)
		if code != http.StatusCreated {
			t.Fatalf("upload %s = %d %s", u.name, code, raw)
		}
		var created struct {
			Data media.Item `json:"data"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		ids[u.name] = created.Data.ID.String()
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code,url_prefix,is_default) VALUES ('de','de',false) ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert de language: %v", err)
	}
	if code, raw := request(t, app, http.MethodPut, "/api/v1/admin/media/"+ids["harbour.png"]+"/translations/de", author,
		`{"alt":"Boote im Morgengrauen","caption":""}`); code != http.StatusOK {
		t.Fatalf("translation put = %d %s", code, raw)
	}
	tests := []struct {
		query string
		code  int
		want  []string
	}{
		{"", http.StatusOK, []string{"done.png", "forest.png", "harbour.png"}},
		{"?q=HARBOUR", http.StatusOK, []string{"harbour.png"}},
		{"?q=pines", http.StatusOK, []string{"forest.png"}},
		{"?q=autumn", http.StatusOK, []string{"forest.png"}},
		{"?q=%25_", http.StatusOK, []string{"done.png"}},
		{"?q=%20%20", http.StatusOK, []string{"done.png", "forest.png", "harbour.png"}},
		{"?q=nothing", http.StatusOK, []string{}},
		{"?q=morgengrauen&lang=de", http.StatusOK, []string{"harbour.png"}},
		{"?q=morgengrauen", http.StatusOK, []string{}},
		{"?q=pines&lang=de", http.StatusOK, []string{"forest.png"}},
		{"?q=%00", http.StatusUnprocessableEntity, nil},
		{"?q=%ff", http.StatusUnprocessableEntity, nil},
		{"?q=" + strings.Repeat("a", content.MaxListQuery+1), http.StatusUnprocessableEntity, nil},
		{"?q=" + strings.Repeat("a", content.MaxListQuery), http.StatusOK, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			code, raw := request(t, app, http.MethodGet, "/api/v1/admin/media"+tt.query, author, "")
			if code != tt.code {
				t.Fatalf("list = %d %s, want %d", code, raw, tt.code)
			}
			if tt.code != http.StatusOK {
				return
			}
			var out struct {
				Data []media.Item `json:"data"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, m := range out.Data {
				got = append(got, m.Filename)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("filenames = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMediaTextValidation(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	longAlt := strings.Repeat("a", 1001)
	longCaption := strings.Repeat("c", 2001)
	invalidUTF8 := string([]byte{0xff})

	for _, tc := range []struct {
		name    string
		alt     string
		caption string
	}{
		{name: "long alt", alt: longAlt, caption: "caption"},
		{name: "long caption", alt: "alt", caption: longCaption},
		{name: "NUL alt", alt: "\x00", caption: "caption"},
		{name: "invalid UTF-8 caption", alt: "alt", caption: invalidUTF8},
	} {
		t.Run("upload "+tc.name, func(t *testing.T) {
			if code, raw := uploadWithText(t, app, author, "valid.png", pngBytes(t), tc.alt, tc.caption); code != http.StatusUnprocessableEntity {
				t.Fatalf("upload status = %d body %s, want 422", code, raw)
			}
		})
	}

	code, raw := upload(t, app, author, "valid.png", pngBytes(t))
	if code != http.StatusCreated {
		t.Fatalf("valid upload = %d %s", code, raw)
	}
	var created struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/admin/media/" + created.Data.ID.String()
	translationPath := path + "/translations/de"
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code,url_prefix,is_default) VALUES ('de','de',false) ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert de language: %v", err)
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "long alt", body: `{"alt":"` + longAlt + `"}`},
		{name: "NUL caption", body: `{"caption":"\u0000"}`},
	} {
		t.Run("patch "+tc.name, func(t *testing.T) {
			if code, raw := request(t, app, http.MethodPatch, path, author, tc.body); code != http.StatusUnprocessableEntity {
				t.Fatalf("patch status = %d body %s, want 422", code, raw)
			}
		})
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "long caption", body: `{"alt":"alt","caption":"` + longCaption + `"}`},
		{name: "NUL alt", body: `{"alt":"\u0000","caption":"caption"}`},
	} {
		t.Run("put "+tc.name, func(t *testing.T) {
			if code, raw := request(t, app, http.MethodPut, translationPath, author, tc.body); code != http.StatusUnprocessableEntity {
				t.Fatalf("put status = %d body %s, want 422", code, raw)
			}
		})
	}

	code, raw = request(t, app, http.MethodPatch, path, author, `{"alt":"`+strings.Repeat("a", 1000)+`","caption":"`+strings.Repeat("c", 2000)+`"}`)
	if code != http.StatusOK {
		t.Fatalf("boundary patch = %d %s, want 200", code, raw)
	}
}

type memoryUploadDriver struct {
	objects map[string][]byte
}

func newMemoryUploadDriver() *memoryUploadDriver {
	return &memoryUploadDriver{objects: map[string][]byte{}}
}

func (d *memoryUploadDriver) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	d.objects[key] = data
	return nil
}

func (d *memoryUploadDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := d.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (d *memoryUploadDriver) Delete(_ context.Context, key string) error {
	delete(d.objects, key)
	return nil
}

func (d *memoryUploadDriver) Stat(_ context.Context, key string) (storage.ObjectInfo, error) {
	data, ok := d.objects[key]
	if !ok {
		return storage.ObjectInfo{}, storage.ErrNotFound
	}
	return storage.ObjectInfo{Size: int64(len(data))}, nil
}

func (d *memoryUploadDriver) PresignPut(_ context.Context, key, mime string, _ int64, expires time.Duration) (storage.SignedPut, error) {
	return storage.SignedPut{
		URL: "https://uploads.example.test/" + key, Method: http.MethodPut,
		Headers: map[string]string{"Content-Type": mime}, ExpiresAt: time.Now().UTC().Add(expires),
	}, nil
}

func signedUploadApp(t *testing.T, driver *memoryUploadDriver) (*fiber.App, *pgxpool.Pool) {
	t.Helper()
	pool := testdb.Open(t)
	app := httpapi.New(httpapi.Deps{
		Pool:          pool,
		Store:         content.NewStore(pool, &testdb.Notifier{}),
		Auth:          auth.NewStore(pool),
		Media:         media.NewStore(pool, driver, &testdb.Notifier{}, testdb.Jobs(t, pool)),
		MediaMaxBytes: 64 << 10,
	})
	return app, pool
}

func signedUploadRequest(t *testing.T, app *fiber.App, token, body string) (int, []byte) {
	t.Helper()
	return request(t, app, http.MethodPost, "/api/v1/admin/media/uploads", token, body)
}

func TestSignedUploadLifecycle(t *testing.T) {
	driver := newMemoryUploadDriver()
	app, pool := signedUploadApp(t, driver)
	author := roleToken(t, pool, "author")
	png := pngBytes(t)
	payload, _ := json.Marshal(map[string]any{"filename": "lake.png", "content_type": "image/png", "size": len(png)})
	code, raw := signedUploadRequest(t, app, author, string(payload))
	if code != http.StatusCreated {
		t.Fatalf("create signed upload = %d %s", code, raw)
	}
	var grant media.SignedUpload
	if err := json.Unmarshal(raw, &grant); err != nil {
		t.Fatal(err)
	}
	if grant.ID.String() == "" || grant.Method != http.MethodPut || grant.Headers["Content-Type"] != "image/png" || grant.UploadURL == "" {
		t.Fatalf("grant = %+v", grant)
	}
	var key, status string
	if err := pool.QueryRow(t.Context(), "SELECT storage_key,status FROM media WHERE id=$1", grant.ID).Scan(&key, &status); err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Fatalf("status = %q", status)
	}
	code, raw = request(t, app, http.MethodGet, "/api/v1/admin/media", author, "")
	if code != http.StatusOK || bytes.Contains(raw, []byte(grant.ID.String())) {
		t.Fatalf("pending row is visible in list = %d %s", code, raw)
	}
	if err := driver.Put(t.Context(), key, bytes.NewReader(png), int64(len(png)), "image/png"); err != nil {
		t.Fatal(err)
	}
	code, raw = request(t, app, http.MethodPost, "/api/v1/admin/media/uploads/"+grant.ID.String()+"/complete", author, "")
	if code != http.StatusOK {
		t.Fatalf("complete = %d %s", code, raw)
	}
	var completed struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &completed); err != nil {
		t.Fatal(err)
	}
	if completed.Data.MIME != "image/png" || completed.Data.Width == nil || *completed.Data.Width != 3 || completed.Data.SHA256 == "" {
		t.Fatalf("completed item = %+v", completed.Data)
	}
	if err := pool.QueryRow(t.Context(), "SELECT status FROM media WHERE id=$1", grant.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "live" {
		t.Fatalf("status after complete = %q", status)
	}

	// The signed URL is still valid; a second PUT through it must not reach live content.
	var liveKey string
	if err := pool.QueryRow(t.Context(), "SELECT storage_key FROM media WHERE id=$1", grant.ID).Scan(&liveKey); err != nil {
		t.Fatal(err)
	}
	if liveKey == key || completed.Data.URL != "/media/"+liveKey {
		t.Fatalf("live key %q, signed key %q, URL %q: the signed URL can still write live content", liveKey, key, completed.Data.URL)
	}
	if _, ok := driver.objects[key]; ok {
		t.Fatal("the pending object was kept after completion")
	}
	if err := driver.Put(t.Context(), key, strings.NewReader("<script>swap</script>"), 21, "image/png"); err != nil {
		t.Fatal(err)
	}
	if got := driver.objects[liveKey]; !bytes.Equal(got, png) {
		t.Fatalf("live object changed after a PUT to the signed key: %q", got)
	}
}

func TestSignedUploadRejectsBadObjectAndDeletesIt(t *testing.T) {
	driver := newMemoryUploadDriver()
	app, pool := signedUploadApp(t, driver)
	author := roleToken(t, pool, "author")
	png := pngBytes(t)
	payload, _ := json.Marshal(map[string]any{"filename": "lake.png", "content_type": "image/png", "size": len(png)})
	code, raw := signedUploadRequest(t, app, author, string(payload))
	if code != http.StatusCreated {
		t.Fatalf("create signed upload = %d %s", code, raw)
	}
	var grant media.SignedUpload
	if err := json.Unmarshal(raw, &grant); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := pool.QueryRow(t.Context(), "SELECT storage_key FROM media WHERE id=$1", grant.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err := driver.Put(t.Context(), key, bytes.NewReader([]byte("%PDF-1.4\nnot a png")), 14, "application/pdf"); err != nil {
		t.Fatal(err)
	}
	code, raw = request(t, app, http.MethodPost, "/api/v1/admin/media/uploads/"+grant.ID.String()+"/complete", author, "")
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("complete mismatched object = %d %s", code, raw)
	}
	if _, err := driver.Open(t.Context(), key); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("mismatched object was not deleted: %v", err)
	}
}

func TestSignedUploadValidationAndLocalDriver(t *testing.T) {
	driver := newMemoryUploadDriver()
	app, pool := signedUploadApp(t, driver)
	author := roleToken(t, pool, "author")
	payload, _ := json.Marshal(map[string]any{"filename": "x.svg", "content_type": "image/svg+xml", "size": 10})
	if code, raw := signedUploadRequest(t, app, author, string(payload)); code != http.StatusUnprocessableEntity {
		t.Fatalf("unsupported type = %d %s", code, raw)
	}
	payload, _ = json.Marshal(map[string]any{"filename": "big.png", "content_type": "image/png", "size": 65 << 10})
	if code, raw := signedUploadRequest(t, app, author, string(payload)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize = %d %s", code, raw)
	}

	localApp, localPool, _ := mediaApp(t)
	localAuthor := roleToken(t, localPool, "author")
	payload, _ = json.Marshal(map[string]any{"filename": "a.png", "content_type": "image/png", "size": 10})
	if code, raw := signedUploadRequest(t, localApp, localAuthor, string(payload)); code != http.StatusNotImplemented {
		t.Fatalf("local signed upload = %d %s", code, raw)
	}
}

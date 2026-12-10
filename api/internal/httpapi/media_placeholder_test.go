package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/media"
)

func opaquePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 6))
	for y := range 6 {
		for x := range 8 {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 90, B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertPlaceholder(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	var hash, dominant *string
	if err := pool.QueryRow(t.Context(), `SELECT blurhash,dominant_color FROM media WHERE id=$1`, id).Scan(&hash, &dominant); err != nil {
		t.Fatal(err)
	}
	if hash == nil || len(*hash) != 28 || dominant == nil || *dominant != "#145aa0" {
		t.Fatalf("placeholder = %v %v, want a 28-character blurhash and #145aa0", hash, dominant)
	}
}

func TestMediaUploadStoresPlaceholder(t *testing.T) {
	app, pool, _ := mediaApp(t)
	author := roleToken(t, pool, "author")
	code, raw := upload(t, app, author, "sea.png", opaquePNG(t))
	if code != http.StatusCreated {
		t.Fatalf("upload = %d %s", code, raw)
	}
	var created struct {
		Data media.Item `json:"data"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	assertPlaceholder(t, pool, created.Data.ID.String())
}

func TestSignedUploadStoresPlaceholder(t *testing.T) {
	driver := newMemoryUploadDriver()
	app, pool := signedUploadApp(t, driver)
	author := roleToken(t, pool, "author")
	data := opaquePNG(t)
	payload, _ := json.Marshal(map[string]any{"filename": "sea.png", "content_type": "image/png", "size": len(data)})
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
	if err := driver.Put(t.Context(), key, bytes.NewReader(data), int64(len(data)), "image/png"); err != nil {
		t.Fatal(err)
	}
	if code, raw := request(t, app, http.MethodPost, "/api/v1/admin/media/uploads/"+grant.ID.String()+"/complete", author, ""); code != http.StatusOK {
		t.Fatalf("complete = %d %s", code, raw)
	}
	assertPlaceholder(t, pool, grant.ID.String())
}

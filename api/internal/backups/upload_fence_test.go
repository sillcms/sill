package backups_test

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

// heldStorage holds every Put until release is closed.
type heldStorage struct {
	storage.Driver
	entered, release chan struct{}
}

func (h heldStorage) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	h.entered <- struct{}{}
	<-h.release
	return h.Driver.Put(ctx, key, r, size, mime)
}

func TestRestoreWaitsForAnAdmittedUpload(t *testing.T) {
	pool := testdb.Open(t)
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	local, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	held := heldStorage{Driver: local, entered: make(chan struct{}, 8), release: make(chan struct{})}
	s := backups.NewStore(pool, jobs, local, backups.Config{Retention: time.Hour, Media: local})
	app := httpapi.New(httpapi.Deps{
		Pool:          pool,
		Store:         content.NewStore(pool, &testdb.Notifier{}),
		Auth:          auth.NewStore(pool),
		Media:         media.NewStore(pool, held, &testdb.Notifier{}, testdb.Jobs(t, pool)),
		MediaMaxBytes: 64 << 10,
		Backups:       s,
	})
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), testdb.User(t, pool, "author"), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, err := w.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(part, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/media", &form)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)

	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status) VALUES ($1, 'restore', 'running')`, id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backups.Unfence(s, context.Background(), id) })

	status := make(chan int, 1)
	go func() {
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
		if err != nil {
			t.Error(err)
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	select {
	case <-held.entered:
	case got := <-status:
		t.Fatalf("upload = %d before it reached storage", got)
	}
	done := make(chan error, 1)
	go func() { done <- backups.Fence(s, t.Context(), id) }()
	// The fence is up before it waits for admitted writes.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		fenced, err := s.Fenced(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if fenced {
			break
		}
		select {
		case err := <-done:
			close(held.release)
			<-status
			t.Fatalf("fence returned (%v) while an admitted upload was still writing", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the fence did not go up")
		}
	}
	select {
	case err := <-done:
		close(held.release)
		<-status
		t.Fatalf("fence returned (%v) while an admitted upload was still writing", err)
	case <-time.After(time.Second):
	}
	close(held.release)
	if got := <-status; got != http.StatusCreated {
		t.Errorf("upload = %d, want 201", got)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("fence: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fence still waiting after the upload finished")
	}
}

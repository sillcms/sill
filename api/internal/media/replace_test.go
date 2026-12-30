package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func pngOf(t *testing.T, w, h int, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = shade
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func storedSum(t *testing.T, driver storage.Driver, key string) string {
	t.Helper()
	r, err := driver.Open(t.Context(), key)
	if err != nil {
		t.Fatalf("open %s: %v", key, err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// storedFiles lists every regular file under root, temporary uploads included.
func storedFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

type replaceFixture struct {
	pool   *pgxpool.Pool
	root   string
	driver storage.Driver
	notify *testdb.Notifier
	store  *Store
	owner  *auth.User
}

func newReplaceFixture(t *testing.T, wrap func(storage.Driver) storage.Driver) replaceFixture {
	t.Helper()
	pool := testdb.Open(t)
	root := t.TempDir()
	local, err := storage.NewLocal(root)
	if err != nil {
		t.Fatal(err)
	}
	var driver storage.Driver = local
	if wrap != nil {
		driver = wrap(local)
	}
	notify := &testdb.Notifier{}
	owner := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	return replaceFixture{pool: pool, root: root, driver: local, notify: notify, store: NewStore(pool, driver, notify, deleteJobs(t, pool)), owner: owner}
}

func (f replaceFixture) upload(t *testing.T, name string, data []byte) Item {
	t.Helper()
	item, err := f.store.Create(t.Context(), name, "alt", "caption", nil, bytes.NewReader(data), 10<<20, f.owner)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	f.notify.Reset()
	return item
}

func TestReplaceOverwritesTheKeyAndKeepsTheFile(t *testing.T) {
	f := newReplaceFixture(t, nil)
	insertMediaLanguage(t, f.pool, "de")
	folder, err := f.store.CreateFolder(t.Context(), FolderInput{Name: "replace-" + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.store.Create(t.Context(), "a.png", "alt", "caption", &folder.ID, bytes.NewReader(pngOf(t, 800, 600, 10)), 10<<20, f.owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE media SET focal_x=0.2,focal_y=0.3 WHERE id=$1`, before.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpdateText(t.Context(), before.ID, "de", Text{Alt: "deutsches Alt", Caption: "deutsche Bildunterschrift"}, f.owner); err != nil {
		t.Fatal(err)
	}
	var beforeBlurhash, beforeDominant string
	if err := f.pool.QueryRow(t.Context(), `SELECT COALESCE(blurhash,''),COALESCE(dominant_color,'') FROM media WHERE id=$1`, before.ID).Scan(&beforeBlurhash, &beforeDominant); err != nil {
		t.Fatal(err)
	}
	f.notify.Reset()

	got, err := f.store.replaceNow(t.Context(), before.ID, bytes.NewReader(pngOf(t, 1200, 600, 200)), 10<<20, f.owner)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if got.ID != before.ID || got.URL != before.URL || got.Filename != before.Filename || got.MIME != "image/png" {
		t.Fatalf("replaced = %+v, want the id, url, filename and type of %+v", got, before)
	}
	if got.Width == nil || *got.Width != 1200 || got.Height == nil || *got.Height != 600 {
		t.Fatalf("size = %v x %v, want 1200 x 600", got.Width, got.Height)
	}
	if got.SHA256 == before.SHA256 || got.FocalX != nil || got.FocalY != nil {
		t.Fatalf("replaced = %+v, want a new sha256 and no focal point", got)
	}
	if got.Alt != "alt" || got.Caption != "caption" || got.FolderID == nil || *got.FolderID != folder.ID || got.UploadedBy == nil || *got.UploadedBy != f.owner.ID || !got.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("replaced = %+v, want texts, folder, uploader and created time kept", got)
	}
	de, err := f.store.GetText(t.Context(), before.ID, "de")
	if err != nil || de.Alt != "deutsches Alt" || de.Caption != "deutsche Bildunterschrift" {
		t.Fatalf("de text = %+v, %v; want the translation kept", de, err)
	}
	stored, err := f.store.Get(t.Context(), before.ID)
	if err != nil || stored.SHA256 != got.SHA256 || *stored.Width != 1200 {
		t.Fatalf("stored row = %+v, %v", stored, err)
	}
	var blurhash, dominant string
	if err := f.pool.QueryRow(t.Context(), `SELECT COALESCE(blurhash,''),COALESCE(dominant_color,'') FROM media WHERE id=$1`, before.ID).Scan(&blurhash, &dominant); err != nil || blurhash == "" || dominant == "" || blurhash == beforeBlurhash || dominant == beforeDominant {
		t.Fatalf("blurhash = %q, dominant = %q, %v; want the new file's placeholder, not %q and %q", blurhash, dominant, err, beforeBlurhash, beforeDominant)
	}
	if sum := storedSum(t, f.driver, before.StorageKey); sum != got.SHA256 {
		t.Fatalf("stored bytes hash %s, row says %s", sum, got.SHA256)
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{before.StorageKey}) {
		t.Fatalf("stored files = %v, want only %s", files, before.StorageKey)
	}
	want := []string{"media:" + before.ID.String(), FileTagPrefix + before.StorageKey, FileVersionTagPrefix + before.SHA256[:8] + ":" + before.StorageKey}
	calls := f.notify.Calls()
	if len(calls) == 0 {
		t.Fatal("Replace published no purge")
	}
	for _, call := range calls {
		if !slices.Equal(call, want) {
			t.Fatalf("purges = %v, want each to be exactly %v", calls, want)
		}
	}
}

func TestReplaceRefusesAnotherType(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 8, 6)), nil); err != nil {
		t.Fatal(err)
	}

	_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(jpg.Bytes()), 10<<20, f.owner)
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "Replacement must be the same file type as the original (image/png)" {
		t.Fatalf("Replace with a JPEG error = %v, want the same-type validation error", err)
	}
	after, err := f.store.Get(t.Context(), item.ID)
	if err != nil || after.SHA256 != item.SHA256 || *after.Width != 8 {
		t.Fatalf("row after refused replace = %+v, %v", after, err)
	}
	if sum := storedSum(t, f.driver, item.StorageKey); sum != item.SHA256 {
		t.Fatal("refused replace changed the stored bytes")
	}
	if len(f.notify.Calls()) != 0 {
		t.Fatalf("refused replace purged %v", f.notify.Calls())
	}
}

func TestReplaceAPDFWithAPDF(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.pdf", []byte("%PDF-1.4\nfirst"))
	got, err := f.store.replaceNow(t.Context(), item.ID, strings.NewReader("%PDF-1.4\nsecond version"), 10<<20, f.owner)
	if err != nil {
		t.Fatalf("Replace PDF: %v", err)
	}
	if got.URL != item.URL || got.Size != int64(len("%PDF-1.4\nsecond version")) || storedSum(t, f.driver, item.StorageKey) != got.SHA256 {
		t.Fatalf("replaced PDF = %+v", got)
	}
}

func TestReplaceErrors(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))

	if _, err := f.store.replaceNow(t.Context(), uuid.New(), bytes.NewReader(pngOf(t, 8, 6, 1)), 10<<20, f.owner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id error = %v, want ErrNotFound", err)
	}
	_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 8, 6, 1)), 10, f.owner)
	var validation ValidationError
	if !errors.As(err, &validation) || validation.Msg != "file is too large" {
		t.Fatalf("over the limit error = %v, want file is too large", err)
	}
	if storedSum(t, f.driver, item.StorageKey) != item.SHA256 {
		t.Fatal("refused replace changed the stored bytes")
	}
}

func TestReplaceNeedsTheCapability(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	for _, tc := range []struct {
		name string
		user *auth.User
	}{
		{"author of another upload", &auth.User{ID: testdb.User(t, f.pool, "author"), Role: auth.RoleAuthor}},
		{"contributor", &auth.User{ID: testdb.User(t, f.pool, "contributor"), Role: auth.RoleContributor}},
		{"no user", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 8, 6, 99)), 10<<20, tc.user); !errors.Is(err, ErrForbidden) {
				t.Fatalf("error = %v, want ErrForbidden", err)
			}
			if storedSum(t, f.driver, item.StorageKey) != item.SHA256 {
				t.Fatal("refused replace changed the stored bytes")
			}
		})
	}
	editor := &auth.User{ID: testdb.User(t, f.pool, "editor"), Role: auth.RoleEditor}
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 8, 6, 50)), 10<<20, editor); err != nil {
		t.Fatalf("editor replace: %v", err)
	}
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 8, 6, 60)), 10<<20, f.owner); err != nil {
		t.Fatalf("author replacing their own upload: %v", err)
	}
}

// replaceNow replaces the file that is stored when it is called.
func (s *Store) replaceNow(ctx context.Context, id uuid.UUID, r io.Reader, max int64, user *auth.User) (Item, error) {
	was, err := s.StoredFile(ctx, id)
	if err != nil {
		return Item{}, err
	}
	return s.Replace(ctx, id, was, r, max, user)
}

// gatedDriver holds the first Put until open is called, and counts Puts.
type gatedDriver struct {
	storage.Driver
	puts    atomic.Int32
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (d *gatedDriver) open() { d.once.Do(func() { close(d.release) }) }

func (d *gatedDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if d.puts.Add(1) == 1 {
		close(d.entered)
		<-d.release
	}
	return d.Driver.Put(ctx, key, r, size, mime)
}

// wait returns once the first Put has started, and fails at once when the
// replace that should get there ends before it.
func (d *gatedDriver) wait(t *testing.T, replaced <-chan error) {
	t.Helper()
	select {
	case <-d.entered:
	case err := <-replaced:
		t.Fatalf("the replace ended before it reached storage: %v", err)
	}
}

// newGate skips the fixture's upload: its Put brings the count to 0.
func newGate(t *testing.T, inner storage.Driver) *gatedDriver {
	d := &gatedDriver{Driver: inner, entered: make(chan struct{}), release: make(chan struct{})}
	d.puts.Store(-1)
	// A failed test must not leave a replace blocked in Put, or cleanup hangs.
	t.Cleanup(d.open)
	return d
}

// waitForLockWait returns once the named session waits on a row lock, and
// fails if a second Put starts first: that replace did not wait for the first one.
// Another session's lock wait says nothing about the request the test started.
// https://github.com/sillcms/sill/issues/1230
func waitForLockWait(t *testing.T, pool *pgxpool.Pool, gate *gatedDriver, applicationName, queryFragment string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if gate != nil && gate.puts.Load() > 1 {
			t.Fatal("a second write reached storage while the first replace held the file")
		}
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname=current_database() AND application_name=$1 AND wait_event_type='Lock'
			AND strpos(query, $2) > 0`, applicationName, queryFragment).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the request the test started never waited for the first replace's row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConcurrentReplacesLeaveMatchingBytesAndRow(t *testing.T) {
	var gate *gatedDriver
	f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
		gate = newGate(t, inner)
		return gate
	})
	item, err := f.store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngOf(t, 8, 6, 10)), 10<<20, f.owner)
	if err != nil {
		t.Fatal(err)
	}

	first := make(chan error, 1)
	go func() {
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 100)), 10<<20, f.owner)
		first <- err
	}()
	gate.wait(t, first)
	secondPool := testdb.OpenWithParam(t, f.pool, "application_name", "second_replace_lock_test")
	secondStore := NewStore(secondPool, gate, f.notify, f.store.jobs)
	second := make(chan error, 1)
	go func() {
		_, err := secondStore.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 16, 6, 200)), 10<<20, f.owner)
		second <- err
	}()
	waitForLockWait(t, f.pool, gate, "second_replace_lock_test", "")
	gate.open()
	if err := <-first; err != nil {
		t.Fatalf("first replace: %v", err)
	}
	if err := <-second; !errors.Is(err, errFileChanged) {
		t.Fatalf("second replace = %v, want the conflict: it started from the file the first one replaced", err)
	}
	row, err := f.store.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum := storedSum(t, f.driver, item.StorageKey); sum != row.SHA256 || *row.Width != 12 {
		t.Fatalf("stored hash %s, row %+v; want the first replace in both", sum, row)
	}
}

// copyingGate is a gatedDriver that can copy, as a bucket can.
type copyingGate struct{ *gatedDriver }

func (d copyingGate) Copy(ctx context.Context, from, to string) error {
	r, err := d.Open(ctx, from)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return d.Driver.Put(ctx, to, r, -1, "")
}

func TestSavesDoNotWaitForTheUploadOfAReplacement(t *testing.T) {
	var gate *gatedDriver
	f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
		gate = newGate(t, inner)
		return copyingGate{gate}
	})
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	entries := content.NewStore(f.pool, &testdb.Notifier{})
	in := content.Input{Type: "post", Slug: "covered", Lang: "en", Title: "Covered", CoverMediaID: content.OptionalID{Set: true, ID: &item.ID}}
	e, err := entries.Create(t.Context(), in, f.owner)
	if err != nil {
		t.Fatal(err)
	}

	replaced := make(chan error, 1)
	go func() {
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 100)), 10<<20, f.owner)
		replaced <- err
	}()
	gate.wait(t, replaced)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	in.Title = "Saved during the upload"
	if _, err := entries.Save(ctx, e.ID, in, f.owner, content.SaveOptions{}); err != nil {
		t.Errorf("save of an entry with the file as its cover, during the upload: %v", err)
	}
	if got := storedSum(t, f.driver, item.StorageKey); got != item.SHA256 {
		t.Error("the file changed before its new bytes were all in storage")
	}
	gate.open()
	if err := <-replaced; err != nil {
		t.Fatalf("replace: %v", err)
	}
	row, err := f.store.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := storedSum(t, f.driver, item.StorageKey); got != row.SHA256 || row.SHA256 == item.SHA256 {
		t.Errorf("stored hash %s, row %s, before %s; want the new file in both", got, row.SHA256, item.SHA256)
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{item.StorageKey}) {
		t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
	}
}

// A bundle can bring a deleted file back under its id with other content, and
// another replace can finish, while a replacement of the old file is uploading.
func TestReplaceLeavesAFileThatChangedDuringItsUpload(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 4, 4)), nil); err != nil {
		t.Fatal(err)
	}
	other := pngOf(t, 4, 4, 200)
	for _, tc := range []struct {
		name, mime string
		data       []byte
		key        func(old string) string
	}{
		{"another type", "image/jpeg", jpg.Bytes(), func(old string) string { return strings.TrimSuffix(old, ".png") + ".jpg" }},
		{"the same type", "image/png", other, func(old string) string { return strings.TrimSuffix(old, ".png") + "-again.png" }},
		{"the same key", "image/png", other, func(old string) string { return old }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gate *gatedDriver
			f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
				gate = newGate(t, inner)
				return copyingGate{gate}
			})
			item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))

			replaced := make(chan error, 1)
			go func() {
				_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 100)), 10<<20, f.owner)
				replaced <- err
			}()
			gate.wait(t, replaced)
			key := tc.key(item.StorageKey)
			if err := f.driver.Put(t.Context(), key, bytes.NewReader(tc.data), int64(len(tc.data)), tc.mime); err != nil {
				t.Fatal(err)
			}
			sum := storedSum(t, f.driver, key)
			if _, err := f.pool.Exec(t.Context(), `DELETE FROM media WHERE id = $1`, item.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, width, height, sha256, uploaded_by, status)
				VALUES ($1, $2, 'again', $3, $4, 4, 4, $5, $6, 'live')`, item.ID, key, tc.mime, len(tc.data), sum, f.owner.ID); err != nil {
				t.Fatal(err)
			}
			gate.open()

			if err := <-replaced; !errors.Is(err, errFileChanged) {
				t.Errorf("replace = %v, want the conflict", err)
			}
			if got := storedSum(t, f.driver, key); got != sum {
				t.Error("the replacement was written over the imported file")
			}
			if row, err := f.store.Get(t.Context(), item.ID); err != nil || row.SHA256 != sum || *row.Width != 4 {
				t.Errorf("row = %+v (%v), want the imported file's as it was", row, err)
			}
			if calls := f.notify.Calls(); len(calls) != 0 {
				t.Errorf("a refused replace purged %v", calls)
			}
		})
	}
}

func TestDeleteDuringReplaceLeavesNoObject(t *testing.T) {
	var gate *gatedDriver
	f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
		gate = newGate(t, inner)
		return gate
	})
	item, err := f.store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngOf(t, 8, 6, 10)), 10<<20, f.owner)
	if err != nil {
		t.Fatal(err)
	}

	replaced := make(chan error, 1)
	go func() {
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 100)), 10<<20, f.owner)
		replaced <- err
	}()
	gate.wait(t, replaced)
	deletePool := testdb.OpenWithParam(t, f.pool, "application_name", "delete_during_replace_lock_test")
	deleteStore := NewStore(deletePool, gate, f.notify, f.store.jobs)
	deleted := make(chan error, 1)
	go func() {
		_, err := deleteStore.Delete(t.Context(), item.ID, f.owner)
		deleted <- err
	}()
	waitForLockWait(t, f.pool, gate, "delete_during_replace_lock_test", "")
	gate.open()
	if err := <-replaced; err != nil {
		t.Fatalf("replace: %v", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := workPurgeJobs(t, f.pool, NewPurgeWorker(f.pool, f.driver, f.notify)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Get(t.Context(), item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(item.StorageKey))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("object at %s after delete: %v", item.StorageKey, err)
	}
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 8, 6, 1)), 10<<20, f.owner); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replace after delete = %v, want ErrNotFound", err)
	}
}

func TestReplaceSanitizesTheNewFile(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	polyglot := append(pngOf(t, 12, 6, 200), []byte("<script>alert(1)</script>")...)

	got, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(polyglot), 10<<20, f.owner)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	r, err := f.driver.Open(t.Context(), item.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	stored, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte("<script>")) || got.Size != int64(len(stored)) {
		t.Fatalf("stored %d bytes (row size %d), want the trailing bytes stripped", len(stored), got.Size)
	}
}

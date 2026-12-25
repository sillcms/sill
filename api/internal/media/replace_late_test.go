package media

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"gocms/api/internal/storage"
)

// lateDriver answers one write to key with an error and stores its bytes only
// when finish is called.
type lateDriver struct {
	storage.Driver
	key    string
	finish func() error
}

func (d *lateDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if key != d.key || d.finish != nil {
		return d.Driver.Put(ctx, key, r, size, mime)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	d.finish = func() error {
		return d.Driver.Put(context.Background(), key, bytes.NewReader(data), size, mime)
	}
	return errLostAnswer
}

func TestAWriteThatEndsAfterItsErrorIsUndone(t *testing.T) {
	late := &lateDriver{}
	f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
		late.Driver = inner
		return late
	})
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	late.key = item.StorageKey
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner); err == nil {
		t.Fatal("Replace reported no error")
	}
	if err := late.finish(); err != nil {
		t.Fatal(err)
	}
	expectSettled(t, f, item, item.SHA256)
}

// The first replace finds no file and stops halfway, which leaves its marker. A
// later one succeeds, and then the file's key holds other bytes than its row.
func TestAMarkerOfAnEarlierReplaceDeletesNoLaterFile(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
		t.Fatal(err)
	}
	stopReplace(t, f, item, pngOf(t, 12, 6, 200), false)
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 16, 6, 90)), 10<<20, f.owner); err != nil {
		t.Fatal(err)
	}
	if err := f.driver.Put(t.Context(), item.StorageKey, strings.NewReader("other bytes"), -1, ""); err != nil {
		t.Fatal(err)
	}
	f.anHourLater(t)
	before := storedFiles(t, f.root)
	if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err == nil {
		t.Error("the cleanup job reported no error")
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, before) || !slices.Contains(files, item.StorageKey) {
		t.Errorf("stored files = %v, want %v as before", files, before)
	}
}

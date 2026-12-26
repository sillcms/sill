package logarchive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

func probeWrite[T any](t *testing.T, path string, rows []T) []byte {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := parquet.NewGenericWriter[T](f, parquet.Compression(&zstd.Codec{}), parquet.MaxRowsPerRowGroup(batchSize))
	if _, err := w.Write(rows); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func probeCorrupt[T any](t *testing.T, rows []T, equal func(a, b T) bool) {
	dir := t.TempDir()
	good := filepath.Join(dir, "a")
	bad := filepath.Join(dir, "b")
	orig := probeWrite(t, good, rows)
	counts := map[string]int{}
	panics := map[string]string{}
	var maxAlloc uint64
	var slow time.Duration
	try := func(label string, content []byte) {
		if err := os.WriteFile(bad, content, 0o600); err != nil {
			t.Fatal(err)
		}
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		start := time.Now()
		func() {
			defer func() {
				if r := recover(); r != nil {
					counts["PANIC"]++
					k := fmt.Sprint(r)
					if len(k) > 90 {
						k = k[:90]
					}
					if _, ok := panics[k]; !ok {
						panics[k] = label
					}
				}
			}()
			same, err := parquetFilesEqual[T](good, bad, equal)
			var d damagedPartError
			switch {
			case errors.As(err, &d):
				counts["damaged"]++
			case err != nil:
				counts["OTHER ERROR "+err.Error()]++
			case same:
				counts["same"]++
			default:
				counts["different"]++
			}
		}()
		if d := time.Since(start); d > slow {
			slow = d
		}
		runtime.ReadMemStats(&m1)
		if a := m1.TotalAlloc - m0.TotalAlloc; a > maxAlloc {
			maxAlloc = a
		}
	}
	for i := range orig {
		for _, v := range []byte{0x00, 0xff, orig[i] ^ 0x01, orig[i] ^ 0x80} {
			if v == orig[i] {
				continue
			}
			c := append([]byte(nil), orig...)
			c[i] = v
			try(fmt.Sprintf("byte %d of %d = %#x (was %#x)", i, len(orig), v, orig[i]), c)
		}
	}
	flips := map[string]int{}
	for k, v := range counts {
		flips[k] = v
	}
	for n := range orig {
		try(fmt.Sprintf("cut at %d", n), orig[:n])
	}
	t.Logf("size %d, byte changes %v", len(orig), flips)
	t.Logf("with cuts %v, slowest %v, most allocated %d MB", counts, slow, maxAlloc>>20)
	keys := []string{}
	for k := range panics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("panic %q first at %s", k, panics[k])
	}
}

func TestProbeCorruptParts(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	u := uuid.NewString()
	logins := []loginRow{}
	for i := range 12 {
		logins = append(logins, loginRow{ID: uuid.NewString(), UserID: &u, Email: fmt.Sprintf("p%d@example.com", i), Success: i%2 == 0, Method: "password", CreatedAt: at.Add(time.Duration(i) * time.Minute)})
	}
	t.Run("login", func(t *testing.T) { probeCorrupt(t, logins, loginRowsEqual) })
	hits := []hitRow{}
	for i := range 12 {
		hits = append(hits, hitRow{RedirectID: uuid.NewString(), Day: at.Truncate(24 * time.Hour), Hits: int64(i)})
	}
	t.Run("hits", func(t *testing.T) { probeCorrupt(t, hits, hitRowsEqual) })
}

func TestProbeMatchedOldPart(t *testing.T) {
	ctx := context.Background()
	store, pool, now := testStore(t, 30)
	day := now.AddDate(0, 0, -365).Truncate(24 * time.Hour)
	insertAuditRow(t, ctx, pool, uuid.New(), "entries.create", day.Add(13*time.Hour))
	store.afterRename = func() error { return errors.New("stopped") }
	t.Logf("run 1: %v", store.Run(ctx))
	store.afterRename = nil
	part := archivePath(store, "audit_log", day)
	old := now.AddDate(0, 0, -31)
	if err := os.Chtimes(part, old, old); err != nil {
		t.Fatal(err)
	}
	t.Logf("run 2: %v", store.Run(ctx))
	entries, _ := os.ReadDir(filepath.Dir(part))
	t.Logf("rows left %d, files left %d", countRows(t, ctx, pool, "audit_log"), len(entries))
}

func TestProbeSecondStartIgnoresFailedParentSync(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fail := func(p string) error {
		if p == base {
			return errors.New("disk error")
		}
		return nil
	}
	_, err1 := createRoot(filepath.Join(base, "archive"), fail)
	_, err2 := createRoot(filepath.Join(base, "archive"), fail)
	t.Logf("start 1: %v; start 2: %v", err1, err2)
}

func TestProbeLinksInsideTheArchive(t *testing.T) {
	ctx := context.Background()
	store, _, now := testStore(t, 30)
	outside := t.TempDir()
	day := filepath.Join(outside, "date=2020-01-01")
	if err := os.MkdirAll(day, 0o755); err != nil {
		t.Fatal(err)
	}
	old := now.AddDate(0, 0, -90)
	target := filepath.Join(outside, "victim.parquet")
	writeFileAt(t, target, old)
	writeFileAt(t, filepath.Join(day, "part-0.parquet"), old)
	writeFileAt(t, filepath.Join(outside, ".part-0-x.parquet.tmp"), old)
	table := filepath.Join(store.dir, "audit_log")
	real := filepath.Join(table, "date=2020-01-02")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	// A date directory that is a link, and a part that is a link to an outside file.
	if err := os.Symlink(day, filepath.Join(table, "date=2020-01-01")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(real, "part-0.parquet")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(store.dir, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	t.Logf("run: %v", store.Run(ctx))
	for _, p := range []string{target, filepath.Join(day, "part-0.parquet"), filepath.Join(outside, ".part-0-x.parquet.tmp")} {
		_, err := os.Stat(p)
		t.Logf("outside %s kept: %v", filepath.Base(p), err == nil)
	}
}

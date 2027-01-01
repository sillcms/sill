package media

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

var errLostAnswer = errors.New("connection reset by peer")

// flakyDriver fails writes to one key: before the bytes are stored, or after,
// as when a bucket's answer is lost. Then reads of that key can fail too.
type flakyDriver struct {
	storage.Driver
	key            string
	before, after  bool
	unreadable     bool
	writes         int
	onWrite        func()
	failEveryWrite bool
}

func (d *flakyDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if key != d.key {
		return d.Driver.Put(ctx, key, r, size, mime)
	}
	d.writes++
	if d.onWrite != nil {
		d.onWrite()
	}
	first := d.writes == 1 || d.failEveryWrite
	if first && d.before {
		return errors.New("the storage refused the write")
	}
	if d.writes > 1 && d.failEveryWrite {
		return errLostAnswer
	}
	if err := d.Driver.Put(ctx, key, r, size, mime); err != nil {
		return err
	}
	if first && d.after {
		return errLostAnswer
	}
	return nil
}

func (d *flakyDriver) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if key == d.key && d.unreadable && d.writes > 0 {
		return nil, errLostAnswer
	}
	return d.Driver.Open(ctx, key)
}

// flakyBucket is a flakyDriver that can copy, as a bucket can.
type flakyBucket struct{ *flakyDriver }

func (d flakyBucket) Copy(ctx context.Context, from, to string) error {
	r, err := d.Open(ctx, from)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return d.Put(ctx, to, r, -1, "")
}

// flakyFixture stores item and has the next writes to its key fail as set says.
func flakyFixture(t *testing.T, bucket bool, set func(*flakyDriver)) (replaceFixture, *flakyDriver, Item) {
	t.Helper()
	flaky := &flakyDriver{}
	f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
		flaky.Driver = inner
		if bucket {
			return flakyBucket{flaky}
		}
		return flaky
	})
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	flaky.key = item.StorageKey
	set(flaky)
	return f, flaky, item
}

// refuseWrites makes PostgreSQL refuse every write to table, at once or not
// until the commit, and until allow is called.
func refuseWrites(t *testing.T, pool *pgxpool.Pool, table string, atCommit bool) (allow func()) {
	t.Helper()
	name := "test_refuse_" + table
	trigger := `CREATE TRIGGER ` + name + ` BEFORE INSERT OR UPDATE ON ` + table
	if atCommit {
		trigger = `CREATE CONSTRAINT TRIGGER ` + name + ` AFTER INSERT OR UPDATE ON ` + table + ` DEFERRABLE INITIALLY DEFERRED`
	}
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION `+name+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refused by the test'; END $$;
		DROP TRIGGER IF EXISTS `+name+` ON `+table+`; `+trigger+` FOR EACH ROW EXECUTE FUNCTION `+name+`()`); err != nil {
		t.Fatal(err)
	}
	allow = func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`() CASCADE`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(allow)
	return allow
}

// recoverOnceHeld has the recovery of a failed replace ask for the row only when
// another session has it. Waiting for the row first is not enough: when the
// replace rolls back, PostgreSQL can give it to the recovery all the same.
type recoverOnceHeld struct{ held chan struct{} }

func (r recoverOnceHeld) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "AND status='live' FOR NO KEY UPDATE") {
		select {
		case <-r.held:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (recoverOnceHeld) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// storeWithOrder is a store on driver whose recovery waits until held is closed.
func storeWithOrder(t *testing.T, f replaceFixture, driver storage.Driver) (store *Store, held chan struct{}) {
	t.Helper()
	held = make(chan struct{})
	config := f.pool.Config()
	config.ConnConfig.Tracer = recoverOnceHeld{held}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return NewStore(pool, driver, f.notify, nil), held
}

// purged reports whether a purge of the replaced file is committed.
func purged(t *testing.T, pool *pgxpool.Pool, item Item) bool {
	t.Helper()
	tags := fileTags(item.ID, item.StorageKey, item.SHA256[:8])
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM purge_generations WHERE tag = ANY($1)`, tags).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count == len(tags)
}

func (f replaceFixture) cleanupWorker(driver storage.Driver) *CleanupWorker {
	return NewCleanupWorker(f.pool, driver, f.notify, f.store.jobs)
}

// anHourLater makes what replaces kept as old as the next run of the cleanup job
// finds it.
func (f replaceFixture) anHourLater(t *testing.T) {
	t.Helper()
	for _, key := range storedFiles(t, f.root) {
		if strings.HasPrefix(key, replaceKeyPrefix) {
			f.backdate(t, key, time.Hour)
		}
	}
}

func (f replaceFixture) backdate(t *testing.T, key string, age time.Duration) {
	t.Helper()
	then := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(f.root, filepath.FromSlash(key)), then, then); err != nil {
		t.Error(err)
	}
}

// keep stores bytes that are not the row's under item's key and the row's file
// where a replace keeps it, as a replace that stopped halfway does.
func (f replaceFixture) keep(t *testing.T, item Item) string {
	t.Helper()
	kept := keptKey(PurgeDeletedArgs{ID: item.ID, Key: item.StorageKey, Version: fileVersion(item.SHA256)}, uuid.New())
	if err := f.store.copyObject(t.Context(), item.StorageKey, kept, item.MIME); err != nil {
		t.Fatal(err)
	}
	if err := f.driver.Put(t.Context(), item.StorageKey, strings.NewReader("the new file"), -1, ""); err != nil {
		t.Fatal(err)
	}
	f.backdate(t, kept, time.Hour)
	return kept
}

// expectSettled runs the cleanup job, once more after an error as River does,
// and checks that only the file with the sha256 want is left, or none.
func expectSettled(t *testing.T, f replaceFixture, item Item, want string) {
	t.Helper()
	f.anHourLater(t)
	worker := f.cleanupWorker(f.driver)
	if worker.Work(t.Context(), nil) != nil {
		if err := worker.Work(t.Context(), nil); err != nil {
			t.Errorf("the cleanup job: %v", err)
		}
	}
	if want == "" {
		if err := workPurgeJobs(t, f.pool, NewPurgeWorker(f.pool, f.driver, f.notify)); err != nil {
			t.Fatal(err)
		}
	}
	files := storedFiles(t, f.root)
	if want == "" {
		if len(files) != 0 {
			t.Errorf("stored files = %v, want none", files)
		}
		return
	}
	if !slices.Equal(files, []string{item.StorageKey}) {
		t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
	}
	row, err := f.store.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum := storedSum(t, f.driver, item.StorageKey); sum != want || row.SHA256 != want {
		t.Errorf("stored bytes hash %.8s, row says %.8s, want %.8s in both", sum, row.SHA256, want)
	}
	if !purged(t, f.pool, item) {
		t.Error("no purge of the file is committed")
	}
}

// expectUnsettled returns the key of the old file that the failed replace kept.
func expectUnsettled(t *testing.T, err error) string {
	t.Helper()
	unsettled, ok := errors.AsType[*UnsettledReplaceError](err)
	if !ok {
		t.Fatalf("Replace = %v, want an UnsettledReplaceError", err)
	}
	return unsettled.Kept
}

func TestAReplaceThatFailsLateLeavesTheRowAndTheFileInStep(t *testing.T) {
	const updateRefused, commitRefused = "update", "commit"
	for _, tc := range []struct {
		name     string
		flaky    func(*flakyDriver)
		refuse   string
		replaced bool // the new file is expected, not the old one
		keeps    bool // the write can still end, so the cleanup job settles it
	}{
		{name: "the answer to the write is lost", flaky: func(d *flakyDriver) { d.after = true }, replaced: true},
		{name: "the write fails", flaky: func(d *flakyDriver) { d.before = true }, keeps: true},
		{name: "the write fails and so does every later one", flaky: func(d *flakyDriver) { d.before, d.failEveryWrite = true, true }, keeps: true},
		{name: "the update is refused", flaky: func(*flakyDriver) {}, refuse: updateRefused},
		{name: "the commit is refused", flaky: func(*flakyDriver) {}, refuse: commitRefused},
		{name: "the answer is lost and the update is refused", flaky: func(d *flakyDriver) { d.after = true }, refuse: updateRefused},
	} {
		for _, bucket := range []bool{false, true} {
			name := tc.name + ", local"
			if bucket {
				name = tc.name + ", bucket"
			}
			t.Run(name, func(t *testing.T) {
				f, _, item := flakyFixture(t, bucket, tc.flaky)
				if tc.refuse != "" {
					refuseWrites(t, f.pool, "media", tc.refuse == commitRefused)
				}
				got, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
				if tc.replaced != (err == nil) {
					t.Errorf("Replace error = %v, want one = %v", err, !tc.replaced)
				}
				if _, unsettled := errors.AsType[*UnsettledReplaceError](err); unsettled {
					t.Errorf("Replace = %v, want an error that leaves no doubt", err)
				}
				row, err := f.store.Get(t.Context(), item.ID)
				if err != nil {
					t.Fatal(err)
				}
				if sum := storedSum(t, f.driver, item.StorageKey); sum != row.SHA256 {
					t.Errorf("stored bytes hash %.8s, row says %.8s", sum, row.SHA256)
				}
				if tc.replaced != (row.SHA256 != item.SHA256) || tc.replaced && got.SHA256 != row.SHA256 {
					t.Errorf("row sha256 %.8s, before %.8s, returned %.8s; want replaced = %v", row.SHA256, item.SHA256, got.SHA256, tc.replaced)
				}
				files := storedFiles(t, f.root)
				if tc.keeps {
					files = slices.DeleteFunc(files, func(key string) bool { return strings.HasPrefix(key, replaceKeyPrefix) })
				}
				if !slices.Equal(files, []string{item.StorageKey}) {
					t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
				}
				calls, want := f.notify.Calls(), fileTags(item.ID, item.StorageKey, item.SHA256[:8])
				if len(calls) == 0 || !slices.Equal(calls[len(calls)-1], want) {
					t.Errorf("purges = %v, want the last to be %v", calls, want)
				}
				if !purged(t, f.pool, item) {
					t.Error("no purge of the file is committed")
				}
				if tc.keeps {
					if n := len(storedFiles(t, f.root)); n != 2 {
						t.Errorf("%d stored files, want the file and its kept copy", n)
					}
					expectSettled(t, f, item, item.SHA256)
				}
			})
		}
	}
}

func TestAReplaceIsDoneWhenOnlyTheCommitAnswerIsLost(t *testing.T) {
	setStorageWorkLimit(t, 2*time.Second, 5*time.Second)
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	loseCommitAnswers(t, f.pool)
	got, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	if err != nil || got.SHA256 == item.SHA256 || got.Width == nil || *got.Width != 12 {
		t.Errorf("Replace = %+v, %v; want the new file, since the commit worked", got, err)
	}
	var sum string
	// FOR SHARE waits for a commit that is still running.
	if err := f.pool.QueryRow(t.Context(), `SELECT sha256 FROM media WHERE id = $1 FOR SHARE`, item.ID).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if stored := storedSum(t, f.driver, item.StorageKey); stored != sum || sum == item.SHA256 {
		t.Errorf("stored bytes hash %.8s, row says %.8s, before %.8s; want the new file in both", stored, sum, item.SHA256)
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{item.StorageKey}) {
		t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
	}
}

func TestAReplaceKeepsBothFilesWhenItCannotCheckItsEnd(t *testing.T) {
	newFile := pngOf(t, 12, 6, 200)
	upload, err := PrepareUpload(bytes.NewReader(newFile), 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	expectBoth := func(t *testing.T, f replaceFixture, item Item, err error) {
		t.Helper()
		if got := storedSum(t, f.driver, expectUnsettled(t, err)); got != item.SHA256 {
			t.Errorf("the kept file hashes %.8s, want the old file %.8s", got, item.SHA256)
		}
		var sums []string
		for _, key := range storedFiles(t, f.root) {
			sums = append(sums, storedSum(t, f.driver, key))
		}
		if !slices.Contains(sums, upload.SHA256) {
			t.Errorf("stored files hash %.8s, want the new file %.8s among them", sums, upload.SHA256)
		}
		expectSettled(t, f, item, item.SHA256)
	}

	for _, bucket := range []bool{false, true} {
		name := "the storage stops answering, local"
		if bucket {
			name = "the storage stops answering, bucket"
		}
		t.Run(name, func(t *testing.T) {
			f, _, item := flakyFixture(t, bucket, func(d *flakyDriver) { d.after, d.failEveryWrite, d.unreadable = true, true, true })
			_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(newFile), 10<<20, f.owner)
			expectBoth(t, f, item, err)
		})
	}

	t.Run("the row cannot be read", func(t *testing.T) {
		setStorageWorkLimit(t, 3*time.Second, 500*time.Millisecond)
		f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
		refuseWrites(t, f.pool, "media", false)
		store, held := storeWithOrder(t, f, flaky)
		// Another session waits for the row and has it once the replace fails.
		release, blocked := make(chan struct{}), make(chan error, 1)
		blockedPool := testdb.OpenWithParam(t, f.pool, "application_name", "replace_row_waiter_test")
		var once sync.Once
		flaky.onWrite = func() {
			once.Do(func() {
				go func() {
					tx, err := blockedPool.Begin(context.Background())
					if err == nil {
						_, err = tx.Exec(context.Background(), `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, item.ID)
						close(held)
						<-release
						_ = tx.Rollback(context.Background())
					}
					blocked <- err
				}()
				waitForLockWait(t, f.pool, nil, "replace_row_waiter_test", "")
			})
		}
		_, err := store.replaceNow(t.Context(), item.ID, bytes.NewReader(newFile), 10<<20, f.owner)
		close(release)
		if err := <-blocked; err != nil {
			t.Fatal(err)
		}
		expectBoth(t, f, item, err)
	})
}

// Both replaces start from the same file. The first one's recovery runs out of
// time while the second one holds the row, so the second one keeps the bytes
// that the first one left behind, and putting those back would settle nothing.
func TestOverlappingReplacesThatFailBringTheOldFileBack(t *testing.T) {
	setStorageWorkLimit(t, 3*time.Second, 500*time.Millisecond)
	f, first, item := flakyFixture(t, false, func(*flakyDriver) {})
	refuseWrites(t, f.pool, "media", false)
	firstFile, secondFile := pngOf(t, 12, 6, 200), pngOf(t, 16, 6, 90)
	second := &flakyDriver{Driver: f.driver, key: item.StorageKey}
	secondPool := testdb.OpenWithParam(t, f.pool, "application_name", "overlapping_replace_lock_test")
	secondStore := NewStore(secondPool, second, f.notify, nil)
	firstStore, held := storeWithOrder(t, f, first)

	var startSecond, awaitFirst sync.Once
	firstDone, secondDone := make(chan struct{}), make(chan error, 1)
	first.onWrite = func() {
		startSecond.Do(func() {
			storageWorkLimit, storageCleanupLimit = 30*time.Second, 30*time.Second // for the second one
			go func() {
				_, err := secondStore.replaceNow(context.Background(), item.ID, bytes.NewReader(secondFile), 10<<20, f.owner)
				secondDone <- err
			}()
			waitForLockWait(t, f.pool, nil, "overlapping_replace_lock_test", "")
		})
	}
	second.onWrite = func() {
		awaitFirst.Do(func() {
			close(held) // the second replace writes with the row locked
			<-firstDone
		})
	}
	_, firstErr := firstStore.replaceNow(t.Context(), item.ID, bytes.NewReader(firstFile), 10<<20, f.owner)
	close(firstDone)
	secondErr := <-secondDone

	expectUnsettled(t, firstErr)
	expectUnsettled(t, secondErr)
	expectSettled(t, f, item, item.SHA256)
}

func TestAReplaceThatPutTheFileBackPurgesLaterWhenThatCannotCommit(t *testing.T) {
	f, _, item := flakyFixture(t, false, func(*flakyDriver) {})
	refuseWrites(t, f.pool, "media", false)
	allow := refuseWrites(t, f.pool, "pending_publish_tags", true)
	_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	allow()
	if purged(t, f.pool, item) {
		t.Fatal("the purge is committed, so the test shows nothing")
	}
	expectUnsettled(t, err)
	expectSettled(t, f, item, item.SHA256)
}

// stoppingDriver ends the goroutine of a replace once the new bytes are stored,
// or before the kept file is deleted. As when the server stops, the transaction
// is rolled back or already committed, and no later step runs.
type stoppingDriver struct {
	storage.Driver
	key            string
	afterTheCommit bool
}

func (d *stoppingDriver) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	err := d.Driver.Put(ctx, key, r, size, mime)
	if key == d.key && !d.afterTheCommit {
		runtime.Goexit()
	}
	return err
}

func (d *stoppingDriver) Delete(ctx context.Context, key string) error {
	if d.afterTheCommit {
		runtime.Goexit()
	}
	return d.Driver.Delete(ctx, key)
}

// stopReplace starts a replace of item that stops halfway.
func stopReplace(t *testing.T, f replaceFixture, item Item, file []byte, afterTheCommit bool) {
	t.Helper()
	store := NewStore(f.pool, &stoppingDriver{Driver: f.driver, key: item.StorageKey, afterTheCommit: afterTheCommit}, f.notify, nil)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_, err := store.replaceNow(context.Background(), item.ID, bytes.NewReader(file), 10<<20, f.owner)
		t.Errorf("Replace = %v, want it to stop halfway", err)
	}()
	<-stopped
	if files := storedFiles(t, f.root); len(files) != 2 {
		t.Errorf("stored files = %v, want the file and what the replace kept", files)
	}
}

func TestTheCleanupJobSettlesAReplaceThatStoppedHalfway(t *testing.T) {
	stoppedFile, nextFile := pngOf(t, 12, 6, 200), pngOf(t, 16, 6, 90)
	sumOf := func(file []byte) string {
		upload, err := PrepareUpload(bytes.NewReader(file), 10<<20)
		if err != nil {
			t.Fatal(err)
		}
		return upload.SHA256
	}
	next := func(t *testing.T, f replaceFixture, item Item) error {
		t.Helper()
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(nextFile), 10<<20, f.owner)
		return err
	}
	for _, tc := range []struct {
		name           string
		afterTheCommit bool
		then           func(*testing.T, replaceFixture, Item)
		want           func(Item) string
	}{
		{name: "before the commit", want: func(old Item) string { return old.SHA256 }},
		{name: "after the commit", afterTheCommit: true, want: func(Item) string { return sumOf(stoppedFile) }},
		{name: "and the next replace works", want: func(Item) string { return sumOf(nextFile) },
			then: func(t *testing.T, f replaceFixture, item Item) {
				if err := next(t, f, item); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "and the next replace fails", want: func(old Item) string { return old.SHA256 },
			then: func(t *testing.T, f replaceFixture, item Item) {
				refuseWrites(t, f.pool, "media", false)
				expectUnsettled(t, next(t, f, item))
			}},
		{name: "and the file is deleted", want: func(Item) string { return "" },
			then: func(t *testing.T, f replaceFixture, item Item) {
				if _, err := f.store.Delete(t.Context(), item.ID, f.owner); err != nil {
					t.Fatal(err)
				}
				if err := workPurgeJobs(t, f.pool, NewPurgeWorker(f.pool, f.driver, f.notify)); err != nil {
					t.Fatal(err)
				}
				if _, err := f.pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now()`); err != nil {
					t.Fatal(err)
				}
				// The stopped server's write can still arrive in the storage.
				if err := f.driver.Put(t.Context(), item.StorageKey, bytes.NewReader(stoppedFile), -1, ""); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReplaceFixture(t, nil)
			item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
			stopReplace(t, f, item, stoppedFile, tc.afterTheCommit)
			if tc.then != nil {
				tc.then(t, f, item)
			}
			expectSettled(t, f, item, tc.want(item))
		})
	}
}

// The storage finishes the write of a replace whose database session broke, and
// whose lock is gone, after the cleanup job ran. Then the server stops.
func TestTheCleanupJobLeavesTheFileOfAReplaceThatMayStillRun(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "it kept the old file"
		if missing {
			name = "it kept a marker"
		}
		t.Run(name, func(t *testing.T) {
			f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
			if missing {
				if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
					t.Fatal(err)
				}
			}
			flaky.onWrite = func() {
				dropTransaction(t, f.pool)
				if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err != nil {
					t.Errorf("the cleanup job: %v", err)
				}
			}
			stopping := f
			stopping.driver = flaky
			stopReplace(t, stopping, item, pngOf(t, 12, 6, 200), false)

			f.anHourLater(t)
			if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err != nil {
				t.Errorf("the next run: %v", err)
			}
			if missing {
				expectMissing(t, f, item)
				return
			}
			expectSettled(t, f, item, item.SHA256)
		})
	}
}

// Neither stored file is the row's when the file was damaged before the replace.
func TestTheCleanupJobLeavesAReplaceItCannotSettle(t *testing.T) {
	f := newReplaceFixture(t, nil)
	damaged, other := f.upload(t, "a.png", pngOf(t, 8, 6, 10)), f.upload(t, "b.png", pngOf(t, 8, 6, 30))
	otherKept := f.keep(t, other)
	if err := f.driver.Put(t.Context(), damaged.StorageKey, strings.NewReader("damaged"), -1, ""); err != nil {
		t.Fatal(err)
	}
	allow := refuseWrites(t, f.pool, "media", false)
	_, err := f.store.replaceNow(t.Context(), damaged.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	kept := expectUnsettled(t, err)
	allow()
	f.backdate(t, kept, 2*signedUploadTTL)
	if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err == nil || !strings.Contains(err.Error(), kept) {
		t.Errorf("the cleanup job = %v, want an error that names %s", err, kept)
	}
	files := storedFiles(t, f.root)
	if !slices.Contains(files, kept) || slices.Contains(files, otherKept) {
		t.Errorf("stored files = %v, want %s left and %s settled", files, kept, otherKept)
	}
}

func TestReplaceBringsBackAMissingFile(t *testing.T) {
	for _, bucket := range []bool{false, true} {
		f, _, item := flakyFixture(t, bucket, func(*flakyDriver) {})
		if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
			t.Fatal(err)
		}
		got, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
		if err != nil {
			t.Fatalf("Replace, bucket = %v: %v", bucket, err)
		}
		if sum := storedSum(t, f.driver, item.StorageKey); sum != got.SHA256 {
			t.Errorf("bucket = %v: stored bytes hash %.8s, row says %.8s", bucket, sum, got.SHA256)
		}
	}
}

// expectMissing checks that item has no file, as before a replace that failed,
// and that nothing else of that replace is left.
func expectMissing(t *testing.T, f replaceFixture, item Item) {
	t.Helper()
	row, err := f.store.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.SHA256 != item.SHA256 {
		t.Errorf("row sha256 %.8s, want %.8s as before", row.SHA256, item.SHA256)
	}
	if files := storedFiles(t, f.root); len(files) != 0 {
		t.Errorf("stored files = %v, want none", files)
	}
	if !purged(t, f.pool, item) {
		t.Error("no purge of the file is committed")
	}
}

func TestAFailedReplaceOfAMissingFileTakesTheNewOneAway(t *testing.T) {
	for _, bucket := range []bool{false, true} {
		name := "local"
		if bucket {
			name = "bucket"
		}
		t.Run(name, func(t *testing.T) {
			f, flaky, item := flakyFixture(t, bucket, func(*flakyDriver) {})
			if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
				t.Fatal(err)
			}
			refuseWrites(t, f.pool, "media", false)
			_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
			if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
				t.Errorf("Replace = %v, want the database's refusal", err)
			}
			if flaky.writes != 1 {
				t.Fatalf("%d writes to the file's key, want the replace's own", flaky.writes)
			}
			expectMissing(t, f, item)
		})
	}
}

func TestTheCleanupJobSettlesAReplaceOfAMissingFile(t *testing.T) {
	file := pngOf(t, 12, 6, 200)
	upload, err := PrepareUpload(bytes.NewReader(file), 10<<20)
	if err != nil {
		t.Fatal(err)
	}
	stop := func(t *testing.T, afterTheCommit bool) (replaceFixture, Item) {
		t.Helper()
		f := newReplaceFixture(t, nil)
		item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
		if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
			t.Fatal(err)
		}
		stopReplace(t, f, item, file, afterTheCommit)
		return f, item
	}
	t.Run("stopped before the commit", func(t *testing.T) {
		f, item := stop(t, false)
		f.anHourLater(t)
		if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err != nil {
			t.Errorf("the cleanup job: %v", err)
		}
		expectMissing(t, f, item)
	})
	t.Run("stopped after the commit", func(t *testing.T) {
		f, item := stop(t, true)
		expectSettled(t, f, item, upload.SHA256)
	})
}

// keepsNothing refuses to store what a replace keeps.
type keepsNothing struct{ storage.Driver }

func (d keepsNothing) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if strings.HasPrefix(key, replaceKeyPrefix) {
		return errors.New("the storage refused the write")
	}
	return d.Driver.Put(ctx, key, r, size, mime)
}

func TestAReplaceOfAMissingFileStopsWhenItCannotLeaveAMarker(t *testing.T) {
	for _, bucket := range []bool{false, true} {
		f, flaky, item := flakyFixture(t, bucket, func(d *flakyDriver) { d.Driver = keepsNothing{d.Driver} })
		if err := f.driver.Delete(t.Context(), item.StorageKey); err != nil {
			t.Fatal(err)
		}
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
		if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
			t.Errorf("Replace, bucket = %v: %v, want the storage's refusal", bucket, err)
		}
		if files := storedFiles(t, f.root); flaky.writes != 0 || len(files) != 0 {
			t.Errorf("bucket = %v: %d writes to the file's key, stored files = %v; want none", bucket, flaky.writes, files)
		}
	}
}

// Only a marker that was read, next to a file that was read too, says that the
// file at the key can go.
func TestARecoveryDeletesNothingWithoutAMarker(t *testing.T) {
	put := func(content string) func(*testing.T, replaceFixture, *flakyDriver, string) {
		return func(t *testing.T, f replaceFixture, _ *flakyDriver, kept string) {
			t.Helper()
			if err := f.driver.Put(t.Context(), kept, strings.NewReader(content), -1, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, f replaceFixture, flaky *flakyDriver, kept string)
	}{
		{"the kept copy is gone", func(t *testing.T, f replaceFixture, _ *flakyDriver, kept string) {
			if err := f.driver.Delete(t.Context(), kept); err != nil {
				t.Fatal(err)
			}
		}},
		{"the kept copy is empty", put("")},
		{"the kept copy is another file", put("another file")},
		{"the kept copy only starts like a marker", put(missingMarker + "more")},
		{"the kept copy cannot be read", func(t *testing.T, f replaceFixture, flaky *flakyDriver, kept string) {
			put(missingMarker)(t, f, flaky, kept)
			flaky.key, flaky.unreadable, flaky.writes = kept, true, 1
		}},
		{"the file cannot be read", func(t *testing.T, f replaceFixture, flaky *flakyDriver, kept string) {
			put(missingMarker)(t, f, flaky, kept)
			flaky.unreadable, flaky.writes = true, 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
			kept := f.keep(t, item)
			tc.set(t, f, flaky, kept)
			before := storedFiles(t, f.root)
			old, _ := keptFor(kept)
			if _, err := f.store.settleReplace(t.Context(), old, kept, nil); err == nil {
				t.Error("settleReplace reported no error")
			}
			if files := storedFiles(t, f.root); !slices.Equal(files, before) || !slices.Contains(files, item.StorageKey) {
				t.Errorf("stored files = %v, want %v as before", files, before)
			}
			if purged(t, f.pool, item) {
				t.Error("a purge of the file is committed")
			}
		})
	}
}

// openHook calls before ahead of the first Open of key.
type openHook struct {
	storage.Driver
	key    string
	before func()
}

func (d *openHook) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if before := d.before; key == d.key && before != nil {
		d.before = nil
		before()
	}
	return d.Driver.Open(ctx, key)
}

// dropTransaction ends the one database session that is in a transaction, as when
// its connection breaks.
func dropTransaction(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var ended int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE pg_terminate_backend(pid, 5000)) FROM pg_stat_activity
		WHERE datname = current_database() AND state = 'idle in transaction'`).Scan(&ended); err != nil || ended != 1 {
		t.Errorf("ended %d sessions, %v; want the one in a transaction", ended, err)
	}
}

func TestARecoveryThatLostItsLockLeavesTheNextFileAlone(t *testing.T) {
	for _, missing := range []bool{false, true} {
		name := "before it puts the old file back"
		if missing {
			name = "before it deletes the new file"
		}
		t.Run(name, func(t *testing.T) {
			f := newReplaceFixture(t, nil)
			item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
			kept := f.keep(t, item)
			if missing {
				if err := f.driver.Put(t.Context(), kept, strings.NewReader(missingMarker), -1, ""); err != nil {
					t.Fatal(err)
				}
			}
			var next Item
			hook := &openHook{Driver: f.driver, key: kept, before: func() {
				dropTransaction(t, f.pool)
				var err error
				if next, err = f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 16, 6, 90)), 10<<20, f.owner); err != nil {
					t.Errorf("the next replace: %v", err)
				}
			}}
			old, _ := keptFor(kept)
			if _, err := NewStore(f.pool, hook, f.notify, nil).settleReplace(t.Context(), old, kept, nil); err == nil {
				t.Error("settleReplace reported no error")
			}
			if sum := storedSum(t, f.driver, item.StorageKey); sum != next.SHA256 {
				t.Errorf("stored bytes hash %.8s, want the next file %.8s", sum, next.SHA256)
			}
		})
	}
}

// staleDisk says that key is not there, as a shared network disk can for a while.
type staleDisk struct {
	storage.Driver
	key string
}

func (d staleDisk) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if key == d.key {
		return nil, storage.ErrNotFound
	}
	return d.Driver.Open(ctx, key)
}

func TestARecoveryDeletesNoFileThatTheStorageSaysIsNotThere(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	old := PurgeDeletedArgs{ID: item.ID, Key: item.StorageKey, Version: fileVersion(item.SHA256)}
	kept := keptKey(old, uuid.New())
	if err := f.driver.Put(t.Context(), kept, strings.NewReader(missingMarker), -1, ""); err != nil {
		t.Fatal(err)
	}
	store := NewStore(f.pool, staleDisk{Driver: f.driver, key: item.StorageKey}, f.notify, nil)
	if _, err := store.settleReplace(t.Context(), old, kept, nil); err != nil {
		t.Errorf("settleReplace: %v", err)
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{item.StorageKey}) {
		t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
	}
	if !purged(t, f.pool, item) {
		t.Error("no purge of the file is committed")
	}
}

// A delete that got the row between the failed replace and its repair has the
// file: nothing is put back, and nothing of the replace stays, also when the
// storage finishes the replace's write after the delete's job.
func TestAFailedReplaceDoesNotPutBackADeletedFile(t *testing.T) {
	f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
	refuseWrites(t, f.pool, "media", false)
	store, gone := storeWithOrder(t, f, flaky)
	store.jobs = f.store.jobs
	deletePool := testdb.OpenWithParam(t, f.pool, "application_name", "failed_replace_delete_lock_test")
	deleteStore := NewStore(deletePool, f.driver, f.notify, f.store.jobs)
	deleted := make(chan error, 1)
	var once sync.Once
	flaky.onWrite = func() {
		once.Do(func() {
			go func() {
				_, err := deleteStore.Delete(context.Background(), item.ID, f.owner)
				close(gone)
				deleted <- err
			}()
			waitForLockWait(t, f.pool, nil, "failed_replace_delete_lock_test", "")
		})
	}
	_, err := store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
		t.Errorf("Replace = %v, want the database's refusal", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if flaky.writes != 1 {
		t.Errorf("%d writes to the file's key, want only the replace's own", flaky.writes)
	}
	purge := NewPurgeWorker(f.pool, f.driver, f.notify)
	for i, args := range testdb.QueuedArgs[PurgeDeletedArgs](t, f.pool, PurgeDeletedArgs{}.Kind()) {
		if err := purge.Work(t.Context(), &river.Job[PurgeDeletedArgs]{Args: args}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := f.driver.Put(t.Context(), item.StorageKey, strings.NewReader("the new file"), -1, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if files := storedFiles(t, f.root); len(files) != 0 {
		t.Errorf("stored files = %v, want none", files)
	}
}

// The repair can also get the row first. The storage never answered the replace's
// write, so the kept copy stays, and the cleanup job finds the file by it.
func TestAWriteThatEndsAfterTheRepairAndTheDeleteLeavesNoFile(t *testing.T) {
	f, _, item := flakyFixture(t, false, func(d *flakyDriver) { d.before = true })
	if _, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner); err == nil {
		t.Fatal("Replace reported no error")
	}
	if _, err := f.store.Delete(t.Context(), item.ID, f.owner); err != nil {
		t.Fatal(err)
	}
	purge := NewPurgeWorker(f.pool, f.driver, f.notify)
	if err := workPurgeJobs(t, f.pool, purge); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `DELETE FROM river_job`); err != nil {
		t.Fatal(err)
	}
	if err := f.driver.Put(t.Context(), item.StorageKey, strings.NewReader("the new file"), -1, ""); err != nil {
		t.Fatal(err)
	}
	f.anHourLater(t)
	if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := workPurgeJobs(t, f.pool, purge); err != nil {
		t.Fatal(err)
	}
	if files := storedFiles(t, f.root); len(files) != 0 {
		t.Errorf("stored files = %v, want none", files)
	}
}

// An import can bring a deleted file back under its id and another key.
func TestTheCleanupJobRemovesWhatIsLeftAtAKeyNoRowNames(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	f.keep(t, item)
	newKey := attemptKey(item.ID, uuid.New(), time.Now(), ".png")
	if err := f.driver.Put(t.Context(), newKey, bytes.NewReader(pngOf(t, 8, 6, 10)), -1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE media SET storage_key = $2 WHERE id = $1`, item.ID, newKey); err != nil {
		t.Fatal(err)
	}
	if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := workPurgeJobs(t, f.pool, NewPurgeWorker(f.pool, f.driver, f.notify)); err != nil {
		t.Fatal(err)
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{newKey}) {
		t.Errorf("stored files = %v, want only %s", files, newKey)
	}
}

// The cleanup job waits for a replace that runs for too long, puts the old file back
// before the replace's own recovery has the row, and then its purge cannot be committed.
func TestARecoveryPurgesWhatAnotherOnePutBack(t *testing.T) {
	f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
	refuseWrites(t, f.pool, "media", false)
	noPurge := deploy.NotifierFunc(func(context.Context, pgx.Tx, []string) error {
		return errors.New("the purge is refused")
	})
	cleanupPool := testdb.OpenWithParam(t, f.pool, "application_name", "media_cleanup_test")
	cleaned := make(chan error, 1)
	var once sync.Once
	flaky.onWrite = func() {
		once.Do(func() {
			f.anHourLater(t)
			go func() {
				cleaned <- NewCleanupWorker(cleanupPool, f.driver, noPurge, f.store.jobs).Work(context.Background(), nil)
			}()
			waitForLockWait(t, f.pool, nil, "media_cleanup_test", "AND status='live' FOR NO KEY UPDATE")
		})
	}
	_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
		t.Errorf("Replace = %v, want the database's refusal", err)
	}
	if err := <-cleaned; err == nil || !strings.Contains(err.Error(), "the purge is refused") {
		t.Fatalf("the cleanup job = %v, want its purge refused after it put the file back", err)
	}
	if flaky.writes != 1 {
		t.Fatalf("the replace wrote the file %d times, so the cleanup job did not put it back first", flaky.writes)
	}
	if !purged(t, f.pool, item) {
		t.Error("no purge of the file is committed")
	}
	if files := storedFiles(t, f.root); !slices.Equal(files, []string{item.StorageKey}) {
		t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
	}
}

func TestTheCleanupJobReachesReplacesPastTheFirstPage(t *testing.T) {
	f := newReplaceFixture(t, nil)
	damaged, other := f.upload(t, "a.png", pngOf(t, 8, 6, 10)), f.upload(t, "b.png", pngOf(t, 8, 6, 30))
	if err := f.driver.Put(t.Context(), damaged.StorageKey, strings.NewReader("damaged"), -1, ""); err != nil {
		t.Fatal(err)
	}
	for range sweepPageSize {
		f.keep(t, damaged)
	}
	otherKept := f.keep(t, other)
	if objects, err := f.driver.(storage.Lister).List(t.Context(), replaceKeyPrefix, "", sweepPageSize); err != nil || objects[len(objects)-1].Key >= otherKept {
		t.Fatalf("%s is on the first page, so the test shows nothing; List error %v", otherKept, err)
	}
	if err := f.cleanupWorker(f.driver).Work(t.Context(), nil); err == nil {
		t.Error("the cleanup job reported no error for the damaged file")
	}
	if sum := storedSum(t, f.driver, other.StorageKey); sum != other.SHA256 {
		t.Errorf("stored bytes hash %.8s, want the old file %.8s back", sum, other.SHA256)
	}
}

// twoPages lists the kept file first on a full page and second on the next one,
// which fails or does not answer until broken is reset. It records the files it opens.
type twoPages struct {
	storage.Driver
	first, second string
	broken        func(context.Context) error
	opened        []string
}

func (d *twoPages) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	d.opened = append(d.opened, key)
	return d.Driver.Open(ctx, key)
}

func (d *twoPages) List(ctx context.Context, prefix, startAfter string, max int) ([]storage.ObjectInfo, error) {
	if prefix != replaceKeyPrefix {
		return nil, nil
	}
	if startAfter != "" {
		if d.broken != nil {
			return nil, d.broken(ctx)
		}
		return []storage.ObjectInfo{{Key: d.second}}, nil
	}
	page := make([]storage.ObjectInfo, max)
	for i := range page {
		page[i].Key = replaceKeyPrefix + "not-a-kept-file"
	}
	page[0].Key = d.first
	return page, nil
}

func TestTheCleanupJobSettlesWhatItListedWhenALaterPageFails(t *testing.T) {
	errPage := errors.New("the storage refused the list")
	for _, tc := range []struct {
		name   string
		broken func(context.Context) error
		want   error
	}{
		{"the page fails", func(context.Context) error { return errPage }, errPage},
		{"the page does not answer", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setStorageWorkLimit(t, 2*time.Second, time.Second)
			f := newReplaceFixture(t, nil)
			first, damaged, second := f.upload(t, "a.png", pngOf(t, 8, 6, 10)), f.upload(t, "b.png", pngOf(t, 8, 6, 20)), f.upload(t, "c.png", pngOf(t, 8, 6, 30))
			pages := &twoPages{Driver: f.driver, first: f.keep(t, first), second: f.keep(t, second), broken: tc.broken}
			worker := f.cleanupWorker(pages)
			if err := worker.Work(t.Context(), nil); !errors.Is(err, tc.want) {
				t.Errorf("the cleanup job = %v, want %v", err, tc.want)
			}
			if sum := storedSum(t, f.driver, first.StorageKey); sum != first.SHA256 {
				t.Errorf("stored bytes hash %.8s, want the old file %.8s back", sum, first.SHA256)
			}

			// A file that can't be settled stays on the first page.
			if err := f.driver.Put(t.Context(), damaged.StorageKey, strings.NewReader("damaged"), -1, ""); err != nil {
				t.Fatal(err)
			}
			pages.first = f.keep(t, damaged)
			if err := worker.Work(t.Context(), nil); !errors.Is(err, tc.want) {
				t.Errorf("the second run = %v, want %v", err, tc.want)
			}
			pages.broken, pages.opened = nil, nil
			if err := worker.Work(t.Context(), nil); err == nil {
				t.Error("the third run reported no error for the damaged file")
			}
			if len(pages.opened) == 0 || pages.opened[0] != second.StorageKey {
				t.Errorf("the third run opened %v, want it to go on with %s", pages.opened, second.StorageKey)
			}
			if sum := storedSum(t, f.driver, second.StorageKey); sum != second.SHA256 {
				t.Errorf("stored bytes hash %.8s, want the old file %.8s back", sum, second.SHA256)
			}
		})
	}
}

// slowDriver takes wait to open a file, or gives up with the caller.
type slowDriver struct {
	storage.Driver
	storage.Lister
	wait map[string]time.Duration
}

func (d slowDriver) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	select {
	case <-time.After(d.wait[key]):
		return d.Driver.Open(ctx, key)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestTheCleanupJobGivesEveryReplaceItsTurn(t *testing.T) {
	setStorageWorkLimit(t, 2*time.Second, time.Second)
	riverDefault := 2 * storageCleanupLimit // it is one minute, twice the real limit too
	f := newReplaceFixture(t, nil)
	slow := slowDriver{Driver: f.driver, Lister: f.driver.(storage.Lister), wait: map[string]time.Duration{}}
	const stalled = 3
	for range stalled {
		item := f.upload(t, "stalled.png", pngOf(t, 8, 6, 10))
		f.keep(t, item)
		slow.wait[item.StorageKey] = time.Hour
	}
	healthy := f.upload(t, "healthy.png", pngOf(t, 8, 6, 30))
	f.keep(t, healthy)
	const orphan = "pending/2026/12/orphan.png"
	if err := f.driver.Put(t.Context(), orphan, strings.NewReader("orphan"), -1, ""); err != nil {
		t.Fatal(err)
	}
	f.backdate(t, orphan, 2*signedUploadTTL)

	worker := f.cleanupWorker(slow)
	for run := range stalled + 1 {
		ctx, cancel := context.WithTimeout(t.Context(), cmp.Or(worker.Timeout(nil), riverDefault))
		if err := worker.Work(ctx, nil); err == nil {
			t.Error("the cleanup job reported no error for the files whose storage does not answer")
		}
		cancel()
		if run == 0 && slices.Contains(storedFiles(t, f.root), orphan) {
			t.Error("the first run did not sweep pending/")
		}
	}
	if sum := storedSum(t, f.driver, healthy.StorageKey); sum != healthy.SHA256 {
		t.Errorf("stored bytes hash %.8s after %d runs, want the old file %.8s back", sum, stalled+1, healthy.SHA256)
	}
}

func TestAFailedReplaceIsSettledOnSlowStorage(t *testing.T) {
	setStorageWorkLimit(t, 20*time.Second, 500*time.Millisecond)
	for _, stopped := range []bool{false, true} {
		name := "by the request"
		if stopped {
			name = "by the cleanup job"
		}
		t.Run(name, func(t *testing.T) {
			wait := map[string]time.Duration{}
			f := newReplaceFixture(t, func(inner storage.Driver) storage.Driver {
				return slowDriver{Driver: inner, Lister: inner.(storage.Lister), wait: wait}
			})
			item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
			wait[item.StorageKey] = time.Second
			if stopped {
				f.keep(t, item)
				if err := f.cleanupWorker(f.store.driver).Work(t.Context(), nil); err != nil {
					t.Errorf("the cleanup job: %v", err)
				}
			} else {
				refuseWrites(t, f.pool, "media", false)
				_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
				if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
					t.Errorf("Replace = %v, want the database's refusal", err)
				}
			}
			if sum := storedSum(t, f.driver, item.StorageKey); sum != item.SHA256 {
				t.Errorf("stored bytes hash %.8s, want the old file %.8s back", sum, item.SHA256)
			}
		})
	}
}

// openGate holds every Open of key until release is closed.
type openGate struct {
	storage.Driver
	storage.Lister
	key              string
	entered, release chan struct{}
}

func (d openGate) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if key == d.key {
		select {
		case d.entered <- struct{}{}:
		default:
		}
		select {
		case <-d.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return d.Driver.Open(ctx, key)
}

func TestTheCleanupJobHoldsUpNeitherPublishesNorSaves(t *testing.T) {
	f := newReplaceFixture(t, nil)
	item := f.upload(t, "a.png", pngOf(t, 8, 6, 10))
	f.keep(t, item)
	gate := openGate{Driver: f.driver, Lister: f.driver.(storage.Lister), key: item.StorageKey, entered: make(chan struct{}, 1), release: make(chan struct{})}
	workers := river.NewWorkers()
	river.AddWorker(workers, f.cleanupWorker(gate))
	published := make(chan struct{}, 1)
	river.AddWorker(workers, river.WorkFunc(func(context.Context, *river.Job[deploy.StaticDeployArgs]) error {
		published <- struct{}{}
		return nil
	}))
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(f.pool), &river.Config{
		Queues:  map[string]river.QueueConfig{"deploy": {MaxWorkers: 1}, PurgeQueue: {MaxWorkers: 2}},
		Workers: workers, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := jobs.Stop(ctx); err != nil {
			t.Errorf("stop river: %v", err)
		}
	})
	t.Cleanup(func() { close(gate.release) })
	insert := func(args river.JobArgs) {
		t.Helper()
		if _, err := jobs.Insert(t.Context(), args, nil); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(done <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("%s after 10s", what)
		}
	}
	insert(CleanupPendingArgs{})
	wait(gate.entered, "the cleanup job has not read the file")
	insert(deploy.StaticDeployArgs{})
	wait(published, "a publish still waits for the cleanup job")
	// The lock that a new reference to the file takes, as from an entry's cover.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := f.pool.Exec(ctx, `SELECT 1 FROM media WHERE id = $1 FOR KEY SHARE`, item.ID); err != nil {
		t.Errorf("saving an entry that uses the file waits for the cleanup job: %v", err)
	}
}

// fakeBucket is an S3 server that keeps objects in memory. A copy to lostKey is
// stored and then answered with an error in a 200 response, as S3 can do.
type fakeBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	lostKey string
	lost    int
}

func (b *fakeBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/media/")
	switch r.Method {
	case http.MethodPut:
		source, err := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if source == "" {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				return
			}
			b.objects[key] = unchunked(data)
			w.Header().Set("ETag", `"put"`)
			return
		}
		data, ok := b.objects[strings.TrimPrefix(strings.TrimPrefix(source, "/"), "media/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		b.objects[key] = data
		if key == b.lostKey && b.lost == 0 {
			b.lost++
			_, _ = io.WriteString(w, `<Error><Code>InternalError</Code></Error>`)
			return
		}
		_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"copy"</ETag></CopyObjectResult>`)
	case http.MethodHead, http.MethodGet:
		data, ok := b.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("ETag", `"object"`)
		http.ServeContent(w, r, "", time.Now(), bytes.NewReader(data))
	case http.MethodDelete:
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	}
}

// unchunked strips the signature lines the S3 client puts around the body when
// the connection is not encrypted.
func unchunked(data []byte) []byte {
	var out []byte
	for {
		line, rest, ok := bytes.Cut(data, []byte("\r\n"))
		size, _, signed := bytes.Cut(line, []byte(";chunk-signature="))
		if !ok || !signed {
			if out == nil {
				return data
			}
			return out
		}
		n := 0
		for _, c := range string(size) {
			n = n*16 + strings.IndexRune("0123456789abcdef", c)
		}
		if n == 0 {
			return out
		}
		out = append(out, rest[:n]...)
		data = rest[n+2:]
	}
}

func TestReplaceInABucketThatLosesTheAnswerToACopy(t *testing.T) {
	for _, refused := range []bool{false, true} {
		name := "the row is updated"
		if refused {
			name = "the update is refused"
		}
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			bucket := &fakeBucket{objects: map[string][]byte{}}
			server := httptest.NewServer(bucket)
			t.Cleanup(server.Close)
			driver, err := storage.NewS3(storage.S3Config{
				Endpoint: server.URL, Region: "us-east-1", Bucket: "media", AccessKeyID: "id", SecretAccessKey: "secret", PathStyle: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx), nil)
			user := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
			item, err := store.Create(t.Context(), "a.png", "", "", nil, bytes.NewReader(pngOf(t, 8, 6, 10)), 1<<20, user)
			if err != nil {
				t.Fatal(err)
			}
			if sum := storedSum(t, driver, item.StorageKey); sum != item.SHA256 {
				t.Fatalf("the fake bucket stored %.8s, want %.8s", sum, item.SHA256)
			}
			bucket.lostKey = item.StorageKey
			if refused {
				refuseWrites(t, pool, "media", false)
			}

			_, err = store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 1<<20, user)
			if refused != (err != nil) {
				t.Errorf("Replace = %v, want an error = %v", err, refused)
			}
			row, err := store.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if sum := storedSum(t, driver, item.StorageKey); sum != row.SHA256 || refused != (sum == item.SHA256) {
				t.Errorf("stored bytes hash %.8s, row says %.8s, before %.8s", sum, row.SHA256, item.SHA256)
			}
			if bucket.lost != 1 || len(bucket.objects) != 1 {
				t.Errorf("%d answers lost, %d objects left; want 1 and only the file", bucket.lost, len(bucket.objects))
			}
		})
	}
}

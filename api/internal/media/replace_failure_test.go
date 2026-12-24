package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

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

// refuseMedia makes PostgreSQL refuse every update of media, at once or not
// until the commit.
func refuseMedia(t *testing.T, pool *pgxpool.Pool, atCommit bool) {
	t.Helper()
	trigger := `CREATE TRIGGER test_refuse_media BEFORE UPDATE ON media`
	if atCommit {
		trigger = `CREATE CONSTRAINT TRIGGER test_refuse_media AFTER UPDATE ON media DEFERRABLE INITIALLY DEFERRED`
	}
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_refuse_media() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'refused by the test'; END $$;
		DROP TRIGGER IF EXISTS test_refuse_media ON media; `+trigger+` FOR EACH ROW EXECUTE FUNCTION test_refuse_media()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS test_refuse_media() CASCADE`); err != nil {
			t.Error(err)
		}
	})
}

func TestAReplaceThatFailsLateLeavesTheRowAndTheFileInStep(t *testing.T) {
	const updateRefused, commitRefused = "update", "commit"
	for _, tc := range []struct {
		name     string
		flaky    func(*flakyDriver)
		refuse   string
		replaced bool // the new file is expected, not the old one
		putBack  bool // the old file is written again
	}{
		{name: "the answer to the write is lost", flaky: func(d *flakyDriver) { d.after = true }, replaced: true},
		{name: "the write fails", flaky: func(d *flakyDriver) { d.before = true }},
		{name: "the write fails and so does every later one", flaky: func(d *flakyDriver) { d.before, d.failEveryWrite = true, true }},
		{name: "the update is refused", flaky: func(*flakyDriver) {}, refuse: updateRefused, putBack: true},
		{name: "the commit is refused", flaky: func(*flakyDriver) {}, refuse: commitRefused, putBack: true},
		{name: "the answer is lost and the update is refused", flaky: func(d *flakyDriver) { d.after = true }, refuse: updateRefused, putBack: true},
	} {
		for _, bucket := range []bool{false, true} {
			name := tc.name + ", local"
			if bucket {
				name = tc.name + ", bucket"
			}
			t.Run(name, func(t *testing.T) {
				f, _, item := flakyFixture(t, bucket, tc.flaky)
				if tc.refuse != "" {
					refuseMedia(t, f.pool, tc.refuse == commitRefused)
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
				if files := storedFiles(t, f.root); !slices.Equal(files, []string{item.StorageKey}) {
					t.Errorf("stored files = %v, want only %s", files, item.StorageKey)
				}
				calls := f.notify.Calls()
				if tc.replaced || tc.putBack {
					want := fileTags(item.ID, item.StorageKey, item.SHA256[:8])
					if len(calls) == 0 || !slices.Equal(calls[len(calls)-1], want) {
						t.Errorf("purges = %v, want the last to be %v", calls, want)
					}
				} else if len(calls) != 0 {
					t.Errorf("purges = %v for a file that never changed", calls)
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
		unsettled, ok := errors.AsType[*UnsettledReplaceError](err)
		if !ok {
			t.Fatalf("Replace = %v, want an UnsettledReplaceError", err)
		}
		if got := storedSum(t, f.driver, unsettled.Kept); got != item.SHA256 {
			t.Errorf("the kept file hashes %.8s, want the old file %.8s", got, item.SHA256)
		}
		var sums []string
		for _, key := range storedFiles(t, f.root) {
			sums = append(sums, storedSum(t, f.driver, key))
		}
		if !slices.Contains(sums, upload.SHA256) {
			t.Errorf("stored files hash %.8s, want the new file %.8s among them", sums, upload.SHA256)
		}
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
		setStorageWorkLimit(t, 10*time.Second, 500*time.Millisecond)
		f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
		refuseMedia(t, f.pool, false)
		// Another session waits for the row and has it once the replace fails.
		release, blocked := make(chan struct{}), make(chan error, 1)
		var once sync.Once
		flaky.onWrite = func() {
			once.Do(func() {
				go func() {
					tx, err := f.pool.Begin(context.Background())
					if err == nil {
						_, err = tx.Exec(context.Background(), `SELECT 1 FROM media WHERE id = $1 FOR UPDATE`, item.ID)
						<-release
						_ = tx.Rollback(context.Background())
					}
					blocked <- err
				}()
				waitForLockWait(t, f.pool, &gatedDriver{})
			})
		}
		_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(newFile), 10<<20, f.owner)
		close(release)
		if err := <-blocked; err != nil {
			t.Fatal(err)
		}
		expectBoth(t, f, item, err)
	})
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

// A delete that got the row between the failed replace and its repair has the
// file: nothing is put back, and nothing of the replace stays.
func TestAFailedReplaceDoesNotPutBackADeletedFile(t *testing.T) {
	f, flaky, item := flakyFixture(t, false, func(*flakyDriver) {})
	refuseMedia(t, f.pool, false)
	deleted := make(chan error, 1)
	var once sync.Once
	flaky.onWrite = func() {
		once.Do(func() {
			go func() { deleted <- f.store.Delete(context.Background(), item.ID, f.owner) }()
			waitForLockWait(t, f.pool, &gatedDriver{})
		})
	}
	_, err := f.store.replaceNow(t.Context(), item.ID, bytes.NewReader(pngOf(t, 12, 6, 200)), 10<<20, f.owner)
	if _, unsettled := errors.AsType[*UnsettledReplaceError](err); err == nil || unsettled {
		t.Errorf("Replace = %v, want the database's refusal", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if flaky.writes != 1 {
		t.Errorf("%d writes to the file's key, want only the replace's own", flaky.writes)
	}
	if err := workPurgeJobs(t, f.pool, NewPurgeWorker(f.pool, f.driver, f.notify)); err != nil {
		t.Fatal(err)
	}
	if files := storedFiles(t, f.root); len(files) != 0 {
		t.Errorf("stored files = %v, want none", files)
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
				refuseMedia(t, pool, false)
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

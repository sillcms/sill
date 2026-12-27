package media

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func deleteJobs(t *testing.T, pool *pgxpool.Pool) *river.Client[pgx.Tx] {
	t.Helper()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	return jobs
}

// workPurgeJobs runs each queued purge job once, as River would, and returns
// the first error.
func workPurgeJobs(t *testing.T, pool *pgxpool.Pool, worker *PurgeWorker) error {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT args FROM river_job WHERE kind = 'purge_deleted_media' AND state = 'available' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := pgx.CollectRows(rows, pgx.RowTo[PurgeDeletedArgs])
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range queued {
		if err := worker.Work(t.Context(), &river.Job[PurgeDeletedArgs]{Args: args}); err != nil {
			return err
		}
	}
	return nil
}

func TestDeleteRemovesTheKeyTheRowHasWhenDeleted(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{"pending/2026/12/a.png": {1}, "2026/12/a.png": {1}}}
	notify := deploy.NotifierFunc(deploy.RecordTagsTx)
	store := NewStore(pool, driver, notify, deleteJobs(t, pool))
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'pending/2026/12/a.png','a.png','image/png',1,'','x',$2,'pending')`, id, userID); err != nil {
		t.Fatal(err)
	}

	// A completion holds the row while it moves the object to its final key.
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), `UPDATE media SET storage_key='2026/12/a.png', status='live' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Delete never waited for the completion's row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := workPurgeJobs(t, pool, NewPurgeWorker(pool, driver, notify)); err != nil {
		t.Fatal(err)
	}
	if _, ok := driver.objects["2026/12/a.png"]; ok {
		t.Fatal("the live object of the deleted row is still stored")
	}
}

// purgeLogDriver records how many purges had been sent when each key was deleted.
type purgeLogDriver struct {
	memoryDriver
	notify    *testdb.Notifier
	deletedAt map[string]int
}

func (d *purgeLogDriver) Delete(ctx context.Context, key string) error {
	d.deletedAt[key] = len(d.notify.Calls())
	return d.memoryDriver.Delete(ctx, key)
}

// The first purge commits while the object is still stored, so a resized copy
// rendered in between would live a year. Delete must purge again afterwards.
func TestDeletePurgesAfterTheObjectIsGone(t *testing.T) {
	pool := testdb.Open(t)
	notify := &testdb.Notifier{}
	driver := &purgeLogDriver{memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}, notify, map[string]int{}}
	store := NewStore(pool, driver, notify, deleteJobs(t, pool))
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
		t.Fatal(err)
	}
	if err := workPurgeJobs(t, pool, NewPurgeWorker(pool, driver, notify)); err != nil {
		t.Fatal(err)
	}
	purgesBefore, ok := driver.deletedAt["2026/12/a.png"]
	if !ok {
		t.Fatal("the object was not deleted")
	}
	calls := notify.Calls()
	if len(calls) <= purgesBefore || !slices.Contains(calls[len(calls)-1], "media:"+id.String()) || !slices.Contains(calls[len(calls)-1], FileTagPrefix+"2026/12/a.png") || !slices.Contains(calls[len(calls)-1], FileVersionTagPrefix+"0123abcd:2026/12/a.png") {
		t.Fatalf("purges = %v, %d of them before the object was deleted; want a media and media-file purge after", calls, purgesBefore)
	}
}

// workerDriver runs a deploy worker while the object is being deleted, as a
// worker that wakes during a slow storage delete would.
type workerDriver struct {
	memoryDriver
	duringDelete func()
}

func (d *workerDriver) Delete(ctx context.Context, key string) error {
	d.duringDelete()
	return d.memoryDriver.Delete(ctx, key)
}

// The worker can take the delete's named change before the object is gone.
// The purge after the deletion must still reach the cache, without adding a
// second run to the history.
func TestDeleteRepurgesWithoutASecondRunWhenTheWorkerRunsDuringTheObjectDelete(t *testing.T) {
	pool := testdb.Open(t)
	var purges [][]string
	worker := deploy.NewWorker(pool, deploy.Settings{Debounce: time.Millisecond}, deploy.PublisherFunc(func(_ context.Context, event deploy.PublishEvent) error {
		purges = append(purges, event.Tags)
		return nil
	}))
	var jobID int64
	work := func() {
		t.Helper()
		jobID++
		job := &river.Job[deploy.StaticDeployArgs]{
			Args:   deploy.StaticDeployArgs{Reason: "content_changed"},
			JobRow: &rivertype.JobRow{ID: jobID},
		}
		if err := worker.Work(t.Context(), job); err != nil {
			t.Fatalf("deploy run: %v", err)
		}
	}
	driver := &workerDriver{memoryDriver: memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}, duringDelete: work}
	notify := &testdb.Notifier{}
	store := NewStore(pool, driver, notify, deleteJobs(t, pool))
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
		t.Fatal(err)
	}
	if err := workPurgeJobs(t, pool, NewPurgeWorker(pool, driver, notify)); err != nil {
		t.Fatal(err)
	}
	work()

	if len(purges) != 2 {
		t.Fatalf("purges = %v, want one before and one after the object delete", purges)
	}
	for i, tags := range purges {
		for _, tag := range []string{"media:" + id.String(), FileTagPrefix + "2026/12/a.png", FileVersionTagPrefix + "0123abcd:2026/12/a.png"} {
			if !slices.Contains(tags, tag) {
				t.Fatalf("purge %d tags = %v, want %q", i+1, tags, tag)
			}
		}
	}
	runs, err := deploy.ListRuns(t.Context(), pool, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Summary != "Deleted file 'a.png'" || runs[0].Status != "succeeded" {
		t.Fatalf("history = %+v, want one succeeded run \"Deleted file 'a.png'\"", runs)
	}
}

// failOnceDriver fails its first object delete, as a storage outage would.
type failOnceDriver struct {
	memoryDriver
	failed bool
}

var errStorageDown = errors.New("storage down")

func (d *failOnceDriver) Delete(ctx context.Context, key string) error {
	if !d.failed {
		d.failed = true
		return errStorageDown
	}
	return d.memoryDriver.Delete(ctx, key)
}

// The row deletion, its named purge and the cleanup job commit together, so a
// failed object delete leaves no live row and a job to run again. The rerun
// removes the object and queues the final purge.
func TestDeleteRetriesTheCleanupWhenTheObjectDeleteFails(t *testing.T) {
	pool := testdb.Open(t)
	driver := &failOnceDriver{memoryDriver: memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}}
	notify := &testdb.Notifier{}
	store := NewStore(pool, driver, notify, deleteJobs(t, pool))
	worker := NewPurgeWorker(pool, driver, notify)
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media WHERE id=$1`, id).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("live rows = %d, %v; want the row deleted", rows, err)
	}
	if err := workPurgeJobs(t, pool, worker); !errors.Is(err, errStorageDown) {
		t.Fatalf("first attempt error = %v, want %v", err, errStorageDown)
	}
	if _, ok := driver.objects["2026/12/a.png"]; !ok || len(notify.Calls()) != 1 {
		t.Fatalf("after the failed attempt the object is stored = %v and purges = %d, want stored and only the delete's purge", ok, len(notify.Calls()))
	}
	// The job is still queued, with the key and version it needs.
	if err := workPurgeJobs(t, pool, worker); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, ok := driver.objects["2026/12/a.png"]; ok {
		t.Fatal("the object is still stored after the retry")
	}
	calls := notify.Calls()
	if len(calls) != 2 || !slices.Contains(calls[1], FileVersionTagPrefix+"0123abcd:2026/12/a.png") {
		t.Fatalf("purges = %v, want the final purge queued by the retry", calls)
	}
}

// pausedDeleteDriver holds each Delete until release is closed, after telling
// entered it has started.
type pausedDeleteDriver struct {
	*memoryDriver
	entered chan struct{}
	release chan struct{}
}

func (d *pausedDeleteDriver) Delete(ctx context.Context, key string) error {
	d.entered <- struct{}{}
	<-d.release
	return d.memoryDriver.Delete(ctx, key)
}

// A WordPress import retry recreates the media row under its stable id. The
// deleted row's cleanup job, paused just before its object delete while the
// retry stores its file and commits its row, must not remove the new file.
func TestDeleteCleanupKeepsTheObjectOfARowRecreatedMidJob(t *testing.T) {
	pool := testdb.Open(t)
	objects := &memoryDriver{objects: map[string][]byte{}}
	notify := deploy.NotifierFunc(deploy.RecordTagsTx)
	store := NewStore(pool, objects, notify, deleteJobs(t, pool))
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	input := pngWithText(t)
	first, err := store.CreateWithID(t.Context(), id, "photo.png", "", "", nil, bytes.NewReader(input), 1<<20, &userID)
	if err != nil {
		t.Fatalf("CreateWithID: %v", err)
	}
	if _, err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
		t.Fatal(err)
	}

	var args PurgeDeletedArgs
	if err := pool.QueryRow(t.Context(), `SELECT args FROM river_job WHERE kind = 'purge_deleted_media'`).Scan(&args); err != nil {
		t.Fatal(err)
	}
	paused := &pausedDeleteDriver{memoryDriver: objects, entered: make(chan struct{}, 1), release: make(chan struct{})}
	worker := NewPurgeWorker(pool, paused, notify)
	jobDone := make(chan error, 1)
	go func() { jobDone <- worker.Work(t.Context(), &river.Job[PurgeDeletedArgs]{Args: args}) }()
	released := false
	defer func() {
		if !released {
			close(paused.release)
			if err := <-jobDone; err != nil {
				t.Errorf("cleanup job: %v", err)
			}
		}
	}()
	select {
	case <-paused.entered:
	case err := <-jobDone:
		released = true // jobDone's only result is consumed here.
		t.Fatalf("cleanup job ended before its object delete: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup job never reached its object delete")
	}

	second, err := store.CreateWithID(t.Context(), id, "photo.png", "", "", nil, bytes.NewReader(input), 1<<20, &userID)
	if err != nil {
		t.Fatalf("recreate: %v", err)
	}
	released = true
	close(paused.release)
	if err := <-jobDone; err != nil {
		t.Fatal(err)
	}
	if _, ok := objects.objects[second.StorageKey]; !ok {
		t.Fatalf("the cleanup job deleted the recreated row's object %s", second.StorageKey)
	}
	if _, ok := objects.objects[first.StorageKey]; ok {
		t.Fatalf("the cleanup job left the deleted row's object %s", first.StorageKey)
	}
}

// A delete that rolls back queues no cleanup.
func TestDeleteQueuesNoCleanupWhenItRollsBack(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}
	store := NewStore(pool, driver, &testdb.Notifier{}, deleteJobs(t, pool))
	ownerID := testdb.User(t, pool, "author")
	otherID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, ownerID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), id, &auth.User{ID: otherID, Role: auth.RoleAuthor}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("Delete error = %v, want %v", err, ErrForbidden)
	}
	var jobs, rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'purge_deleted_media'`).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media WHERE id=$1`, id).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 || rows != 1 {
		t.Fatalf("cleanup jobs = %d, live rows = %d; want 0 and 1", jobs, rows)
	}
}

// A save locks the entry and then the cover it names. Deleting the file clears
// the cover, on entries and on working drafts.
func TestDeleteLocksTheEntriesItCoversFirst(t *testing.T) {
	for _, table := range []string{"entries", "entry_drafts"} {
		t.Run(table, func(t *testing.T) {
			pool := testdb.Open(t)
			store := NewStore(pool, &memoryDriver{objects: map[string][]byte{}}, deploy.NotifierFunc(deploy.RecordTagsTx), deleteJobs(t, pool))
			owner := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
			id, entry := uuid.New(), uuid.New()
			for _, q := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'a.png','a.png','image/png',1,'','x',$2,'live')`, []any{id, owner.ID}},
				{`INSERT INTO entries (id, type, slug, lang, translation_group, title) VALUES ($1, 'post', 'covered', 'en', $1, 'Covered')`, []any{entry}},
				{`INSERT INTO entry_drafts (entry_id, type, slug, lang, title) VALUES ($1, 'post', 'covered', 'en', 'Covered')`, []any{entry}},
				{map[string]string{
					"entries":      `UPDATE entries SET cover_media_id = $2 WHERE id = $1`,
					"entry_drafts": `UPDATE entry_drafts SET cover_media_id = $2 WHERE entry_id = $1`,
				}[table], []any{entry, id}},
			} {
				if _, err := pool.Exec(t.Context(), q.sql, q.args...); err != nil {
					t.Fatal(err)
				}
			}
			testdb.LocksInOrder(t, pool, func() error {
				_, err := store.Delete(t.Context(), id, owner)
				return err
			},
				`SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entry, `SELECT 1 FROM media WHERE id = $1 FOR KEY SHARE`, id)
		})
	}
}

func TestDeleteLocksACoverChosenWhileItWaits(t *testing.T) {
	t.Run("starts again", func(t *testing.T) {
		deleteDuringNewCover(t, func(s *Store, ctx context.Context, id uuid.UUID, u *auth.User) error {
			_, err := s.Delete(ctx, id, u)
			return err
		}, nil, 0)
	})
	t.Run("one try gives up and changes nothing", func(t *testing.T) {
		deleteDuringNewCover(t, func(s *Store, ctx context.Context, id uuid.UUID, u *auth.User) error {
			_, err := s.delete(ctx, id, u)
			return err
		}, db.ErrConflict, 2)
	})
}

// deleteDuringNewCover runs del while a second entry takes the file as its cover
// and is then locked by a write that wants both entries.
func deleteDuringNewCover(t *testing.T, del func(*Store, context.Context, uuid.UUID, *auth.User) error, want error, wantCovers int) {
	t.Helper()
	pool := testdb.Open(t)
	store := NewStore(pool, &memoryDriver{objects: map[string][]byte{}}, deploy.NotifierFunc(deploy.RecordTagsTx), deleteJobs(t, pool))
	owner := &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor}
	id := uuid.New()
	first, second := uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("00000000-0000-4000-8000-000000000002")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'a.png','a.png','image/png',1,'','x',$2,'live')`, id, owner.ID)
	exec(`INSERT INTO entries (id, type, slug, lang, translation_group, title) VALUES ($1, 'post', 'first', 'en', $1, 'First'), ($2, 'post', 'second', 'en', $2, 'Second')`, first, second)
	const setCover = `UPDATE entries SET cover_media_id = $2 WHERE id = $1`
	exec(setCover, second, id)

	const lock = `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`
	results := testdb.Queue(t, pool, lock, second,
		func() error { return del(store, t.Context(), id, owner) },
		func() error {
			if _, err := pool.Exec(t.Context(), setCover, first, id); err != nil {
				return err
			}
			return pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
				for _, entry := range []uuid.UUID{first, second} {
					if _, err := tx.Exec(t.Context(), lock, entry); err != nil {
						return err
					}
				}
				return nil
			})
		})
	if !errors.Is(results[0], want) {
		t.Errorf("delete: %v, want %v", results[0], want)
	}
	if results[1] != nil {
		t.Errorf("the write that wants both entries: %v", results[1])
	}
	var covers int
	if err := pool.QueryRow(t.Context(), `SELECT count(cover_media_id) FROM entries`).Scan(&covers); err != nil {
		t.Fatal(err)
	}
	if covers != wantCovers {
		t.Errorf("%d entries have the cover, want %d", covers, wantCovers)
	}
}

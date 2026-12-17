package media

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func TestDeleteRemovesTheKeyTheRowHasWhenDeleted(t *testing.T) {
	pool := testdb.Open(t)
	driver := &memoryDriver{objects: map[string][]byte{"pending/2026/12/a.png": {1}, "2026/12/a.png": {1}}}
	store := NewStore(pool, driver, deploy.NotifierFunc(deploy.RecordTagsTx))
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
	go func() { done <- store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}) }()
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
	store := NewStore(pool, driver, notify)
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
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
	work := func() {
		t.Helper()
		if err := worker.Work(t.Context(), &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: "content_changed"}}); err != nil {
			t.Fatalf("deploy run: %v", err)
		}
	}
	driver := &workerDriver{memoryDriver: memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}, duringDelete: work}
	store := NewStore(pool, driver, &testdb.Notifier{})
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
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

type failingDeleteDriver struct{ memoryDriver }

var errStorageDown = errors.New("storage down")

func (*failingDeleteDriver) Delete(context.Context, string) error { return errStorageDown }

// The row deletion and its named purge commit before the object is deleted,
// so a failed object delete leaves no live row pointing at the object. The
// error goes back to the caller, whose request log records it.
func TestDeleteKeepsTheRowDeletedWhenTheObjectDeleteFails(t *testing.T) {
	pool := testdb.Open(t)
	driver := &failingDeleteDriver{memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}}
	store := NewStore(pool, driver, &testdb.Notifier{})
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); !errors.Is(err, errStorageDown) {
		t.Fatalf("Delete error = %v, want %v", err, errStorageDown)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM media WHERE id=$1`, id).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatal("the media row is still live after its object delete failed")
	}
	var summaries []string
	rs, err := pool.Query(t.Context(), `SELECT summary FROM pending_publish_changes`)
	if err != nil {
		t.Fatal(err)
	}
	if summaries, err = pgx.CollectRows(rs, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(summaries, []string{"Deleted file 'a.png'"}) {
		t.Fatalf("pending changes = %v, want the committed deletion", summaries)
	}
}

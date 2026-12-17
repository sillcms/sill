package media

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

// drainingDriver stands in for a deploy worker that wakes while the object is
// being deleted: when the object goes, it takes whatever is pending as a run.
type drainingDriver struct {
	memoryDriver
	drain func() drainedRun
	runs  []drainedRun
}

type drainedRun struct {
	tags      []string
	summaries []string
}

func (d *drainingDriver) Delete(ctx context.Context, key string) error {
	d.runs = append(d.runs, d.drain())
	return d.memoryDriver.Delete(ctx, key)
}

// A deploy run drains the tags and changes pending when it starts. A delete
// must reach history as one named run however the worker interleaves with it.
func TestDeleteYieldsOneNamedRunWhenTheWorkerDrainsDuringTheObjectDelete(t *testing.T) {
	pool := testdb.Open(t)
	drain := func() drainedRun {
		var run drainedRun
		rows, err := pool.Query(t.Context(), `DELETE FROM pending_publish_tags RETURNING tag`)
		if err != nil {
			t.Fatal(err)
		}
		if run.tags, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		rows, err = pool.Query(t.Context(), `DELETE FROM pending_publish_changes RETURNING summary`)
		if err != nil {
			t.Fatal(err)
		}
		if run.summaries, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		return run
	}
	driver := &drainingDriver{memoryDriver: memoryDriver{objects: map[string][]byte{"2026/12/a.png": {1}}}, drain: drain}
	store := NewStore(pool, driver, &testdb.Notifier{})
	userID := testdb.User(t, pool, "author")
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'2026/12/a.png','a.png','image/png',1,'','0123abcdx',$2,'live')`, id, userID); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), id, &auth.User{ID: userID, Role: auth.RoleAuthor}); err != nil {
		t.Fatal(err)
	}
	driver.runs = append(driver.runs, drain())

	var runs []drainedRun
	for _, r := range driver.runs {
		if len(r.tags) > 0 || len(r.summaries) > 0 {
			runs = append(runs, r)
		}
	}
	if len(runs) != 1 {
		t.Fatalf("a delete produced %d runs, want 1: %+v", len(runs), runs)
	}
	if want := []string{"Deleted file 'a.png'"}; !slices.Equal(runs[0].summaries, want) {
		t.Fatalf("run changes = %v, want %v", runs[0].summaries, want)
	}
	for _, tag := range []string{"media:" + id.String(), FileTagPrefix + "2026/12/a.png", FileVersionTagPrefix + "0123abcd:2026/12/a.png"} {
		if !slices.Contains(runs[0].tags, tag) {
			t.Fatalf("run tags = %v, want %q purged", runs[0].tags, tag)
		}
	}
}

package media

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

// The cover of work that is due to go live changes only by someone who may
// publish that work.
func TestCoverOfScheduledWorkNeedsThePublishRight(t *testing.T) {
	for form, schedule := range map[string][]string{
		"entry": {`UPDATE entries SET status = 'scheduled', publish_at = now() + interval '1 day' WHERE id = $1 AND $2::uuid IS NOT NULL`},
		"change": {`INSERT INTO entry_drafts (entry_id, type, slug, lang, title, cover_media_id, publish_at)
			VALUES ($1, 'post', 'covered', 'en', 'Covered', $2, now() + interval '1 day')`},
		"release": {`INSERT INTO releases (id, name, status, publish_at) VALUES ($1, 'Launch', 'scheduled', now() + interval '1 day') RETURNING $2::uuid`,
			`INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, cover_media_id, release_status)
			VALUES ($1, $1, 'new', 1, 0, 'post', 'en', 'Covered', 'covered', '[]', '{}', $2, 'scheduled')`},
	} {
		t.Run(form, func(t *testing.T) {
			f := newCoverFixture(t)
			// Only the scheduled work itself names the file, except for an entry.
			if form != "entry" {
				f.exec(t, `UPDATE entries SET cover_media_id = NULL WHERE id = $1`, f.entry)
			}
			for _, sql := range schedule {
				f.exec(t, sql, f.entry, f.file)
			}
			replace := func(u *auth.User) error {
				_, err := f.store.replaceNow(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, u)
				return err
			}
			if err := replace(f.uploader); !errors.Is(err, db.ErrConflict) {
				t.Errorf("replace by the uploader = %v, want a conflict", err)
			}
			if _, err := f.store.Delete(t.Context(), f.file, f.uploader); !errors.Is(err, db.ErrConflict) {
				t.Errorf("delete by the uploader = %v, want a conflict", err)
			}
			if _, err := f.store.Get(t.Context(), f.file); err != nil {
				t.Fatalf("the file after the refusals: %v", err)
			}
			editor := &auth.User{ID: testdb.User(t, f.pool, "editor"), Role: auth.RoleEditor}
			if err := replace(editor); err != nil {
				t.Errorf("replace by an editor who may publish: %v", err)
			}
			if _, err := f.store.Delete(t.Context(), f.file, editor); err != nil {
				t.Errorf("delete by an editor who may publish: %v", err)
			}
		})
	}
}

// The same holds for a file the scheduled work shows in its body, as its share
// image or in a custom field.
func TestFileInScheduledWorkNeedsThePublishRight(t *testing.T) {
	const key = "2026/12/123e4567-e89b-42d3-a456-426614174000.png"
	for use, values := range map[string][3]string{
		"body":        {`[{"_type":"image","src":"/media/` + key + `"}]`, `{}`, `{}`},
		"share image": {`[]`, `{"og_image":"/media/` + key + `"}`, `{}`},
		"field":       {`[]`, `{}`, `{"poster":"$file"}`},
	} {
		for form, schedule := range map[string]string{
			"entry": `UPDATE entries SET body = $2, seo = $3, fields = $4, status = 'scheduled', publish_at = now() + interval '1 day' WHERE id = $1`,
			"change": `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, body, seo, fields, publish_at)
				VALUES ($1, 'post', 'covered', 'en', 'Covered', $2, $3, $4, now() + interval '1 day')`,
			"release": `INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, fields, release_status)
				VALUES ($1, $1, 'new', 1, 0, 'post', 'en', 'Covered', 'covered', $2, $3, $4, 'scheduled')`,
		} {
			t.Run(use+" of "+form, func(t *testing.T) {
				f := newCoverFixture(t)
				f.exec(t, `UPDATE entries SET cover_media_id = NULL WHERE id = $1`, f.entry)
				f.exec(t, `UPDATE media SET storage_key = $2 WHERE id = $1`, f.file, key)
				if form == "release" {
					f.exec(t, `INSERT INTO releases (id, name, status, publish_at) VALUES ($1, 'Launch', 'scheduled', now() + interval '1 day')`, f.entry)
				}
				f.exec(t, schedule, f.entry, values[0], values[1], strings.Replace(values[2], "$file", f.file.String(), 1))
				if _, err := f.store.replaceNow(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.uploader); !errors.Is(err, db.ErrConflict) {
					t.Errorf("replace by the uploader = %v, want a conflict", err)
				}
				if _, err := f.store.Delete(t.Context(), f.file, f.uploader); !errors.Is(err, db.ErrConflict) {
					t.Errorf("delete by the uploader = %v, want a conflict", err)
				}
				editor := &auth.User{ID: testdb.User(t, f.pool, "editor"), Role: auth.RoleEditor}
				if _, err := f.store.Delete(t.Context(), f.file, editor); err != nil {
					t.Errorf("delete by an editor who may publish: %v", err)
				}
			})
		}
	}
}

// A field that is not declared a media field only mentions the file, even when
// its value is the file's id.
func TestFileIDInAnotherFieldOfAScheduledReleaseDoesNotHoldTheFile(t *testing.T) {
	f := newCoverFixture(t)
	f.exec(t, `UPDATE entries SET cover_media_id = NULL WHERE id = $1`, f.entry)
	f.exec(t, `INSERT INTO media_field_keys (type, keys) VALUES ('post', '{poster}')`)
	f.exec(t, `INSERT INTO releases (id, name, status, publish_at) VALUES ($1, 'Launch', 'scheduled', now() + interval '1 day')`, f.entry)
	f.exec(t, `INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, type, lang, title, slug, body, seo, fields, release_status)
		VALUES ($1, $1, 'new', 1, 0, 'post', 'en', 'Covered', 'covered', '[]', '{}', jsonb_build_object('note', $2::text), 'scheduled')`, f.entry, f.file)
	if _, err := f.store.replaceNow(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.uploader); err != nil {
		t.Errorf("replace by the uploader: %v", err)
	}
	if _, err := f.store.Delete(t.Context(), f.file, f.uploader); err != nil {
		t.Errorf("delete by the uploader: %v", err)
	}
}

func TestCoverOfUnscheduledWorkStaysWithItsUploader(t *testing.T) {
	f := newCoverFixture(t)
	if _, err := f.store.replaceNow(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.uploader); err != nil {
		t.Errorf("replace: %v", err)
	}
	if _, err := f.store.Delete(t.Context(), f.file, f.uploader); err != nil {
		t.Errorf("delete: %v", err)
	}
	if _, err := f.store.Get(t.Context(), f.file); !errors.Is(err, ErrNotFound) {
		t.Errorf("the file after the delete = %v, want ErrNotFound", err)
	}
}

// A replace that reads the covers before a schedule commits must not write
// after it: the entry lock makes the schedule either visible or later.
func TestReplaceWaitsForAScheduleOfItsCover(t *testing.T) {
	f := newCoverFixture(t)
	f.exec(t, `UPDATE entries SET status = 'published', cover_media_id = NULL WHERE id = $1`, f.entry)
	f.exec(t, `INSERT INTO entry_drafts (entry_id, type, slug, lang, title, cover_media_id)
		VALUES ($1, 'post', 'covered', 'en', 'Covered', $2)`, f.entry, f.file)
	gate := &gatedDriver{Driver: &memoryDriver{objects: map[string][]byte{}}, entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(gate.open)
	f.store = NewStore(f.pool, gate, f.store.notify, deleteJobs(t, f.pool))
	contentStore := content.NewStore(f.pool, &testdb.Notifier{})
	editor := &auth.User{ID: testdb.User(t, f.pool, "editor"), Role: auth.RoleEditor}

	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM entry_drafts WHERE entry_id = $1 FOR UPDATE`, f.entry); err != nil {
		t.Fatal(err)
	}
	scheduled := make(chan error, 1)
	go func() {
		_, err := contentStore.ScheduleDraft(t.Context(), f.entry, time.Now().Add(time.Hour), editor)
		scheduled <- err
	}()
	waitForLockWaits(t, f.pool, 1)

	replaced := make(chan error, 1)
	go func() {
		_, err := f.store.replaceNow(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.uploader)
		replaced <- err
	}()
	reachedPut, waitsForEntry := false, false
	deadline := time.Now().Add(5 * time.Second)
	for !reachedPut && !waitsForEntry && time.Now().Before(deadline) {
		select {
		case <-gate.entered:
			reachedPut = true
		case err := <-replaced:
			t.Fatalf("the replace ended before it reached storage or waited: %v", err)
		default:
			waitsForEntry = lockWaits(t, f.pool) >= 2
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !reachedPut && !waitsForEntry {
		gate.open()
		_ = tx.Commit(context.WithoutCancel(t.Context()))
		t.Fatal("replace neither reached storage nor waited for the entry being scheduled")
	}
	if err := tx.Commit(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	if err := <-scheduled; err != nil {
		t.Fatalf("schedule the cover's entry: %v", err)
	}
	gate.open()
	if err := <-replaced; !errors.Is(err, db.ErrConflict) {
		t.Errorf("replace that checked before the schedule committed = %v, want a conflict", err)
	}
	if got := gate.puts.Load(); got != 0 {
		t.Errorf("replace reached storage %d times, want not at all", got)
	}
}

func waitForLockWaits(t *testing.T, pool *pgxpool.Pool, want int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if lockWaits(t, pool) >= want {
			return
		}
	}
	t.Fatalf("lock waits never reached %d", want)
}

func lockWaits(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var waiting int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

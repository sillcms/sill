package media

import (
	"bytes"
	"errors"
	"testing"

	"gocms/api/internal/auth"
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
			`INSERT INTO release_entries (release_id, entry_id, kind, pinned_version, pinned_terms_version, title, slug, body, seo, cover_media_id, release_status)
			VALUES ($1, $1, 'new', 1, 0, 'Covered', 'covered', '[]', '{}', $2, 'scheduled')`},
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
				_, err := f.store.Replace(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, u)
				return err
			}
			if err := replace(f.uploader); !errors.Is(err, db.ErrConflict) {
				t.Errorf("replace by the uploader = %v, want a conflict", err)
			}
			if err := f.store.Delete(t.Context(), f.file, f.uploader); !errors.Is(err, db.ErrConflict) {
				t.Errorf("delete by the uploader = %v, want a conflict", err)
			}
			if _, err := f.store.Get(t.Context(), f.file); err != nil {
				t.Fatalf("the file after the refusals: %v", err)
			}
			editor := &auth.User{ID: testdb.User(t, f.pool, "editor"), Role: auth.RoleEditor}
			if err := replace(editor); err != nil {
				t.Errorf("replace by an editor who may publish: %v", err)
			}
			if err := f.store.Delete(t.Context(), f.file, editor); err != nil {
				t.Errorf("delete by an editor who may publish: %v", err)
			}
		})
	}
}

func TestCoverOfUnscheduledWorkStaysWithItsUploader(t *testing.T) {
	f := newCoverFixture(t)
	if _, err := f.store.Replace(t.Context(), f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.uploader); err != nil {
		t.Errorf("replace: %v", err)
	}
	if err := f.store.Delete(t.Context(), f.file, f.uploader); err != nil {
		t.Errorf("delete: %v", err)
	}
	if _, err := f.store.Get(t.Context(), f.file); !errors.Is(err, ErrNotFound) {
		t.Errorf("the file after the delete = %v, want ErrNotFound", err)
	}
}

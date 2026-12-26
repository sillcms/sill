package media

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

type coverFixture struct {
	pool            *pgxpool.Pool
	store           *Store
	uploader, other *auth.User
	file, entry     uuid.UUID
}

// newCoverFixture makes a file that is the cover of an entry another author wrote.
func newCoverFixture(t *testing.T) coverFixture {
	t.Helper()
	pool := testdb.Open(t)
	f := coverFixture{
		pool:     pool,
		store:    NewStore(pool, &memoryDriver{objects: map[string][]byte{}}, deploy.NotifierFunc(deploy.RecordTagsTx), deleteJobs(t, pool)),
		uploader: &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor},
		other:    &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor},
		file:     uuid.New(), entry: uuid.New(),
	}
	f.exec(t, `INSERT INTO media (id,storage_key,filename,mime,size,alt,sha256,uploaded_by,status) VALUES ($1,'a.png','a.png','image/png',1,'','x',$2,'live')`, f.file, f.uploader.ID)
	f.exec(t, `INSERT INTO entries (id, type, slug, lang, translation_group, title, author_id, cover_media_id)
		VALUES ($1, 'post', 'covered', 'en', $1, 'Covered', $2, $3)`, f.entry, f.other.ID, f.file)
	return f
}

func (f coverFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// deleteWhile runs a delete while another transaction holds the row lock names.
func (f coverFixture) deleteWhile(t *testing.T, u *auth.User, lock string, id uuid.UUID) error {
	t.Helper()
	return f.while(t, lock, id, func(ctx context.Context) error {
		_, err := f.store.Delete(ctx, f.file, u)
		return err
	})
}

func (f coverFixture) while(t *testing.T, lock string, id uuid.UUID, op func(context.Context) error) error {
	t.Helper()
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), lock, id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	return op(ctx)
}

func (f coverFixture) requireUnchanged(t *testing.T) {
	t.Helper()
	var covers, jobs int
	if err := f.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM entries e JOIN media m ON m.id = e.cover_media_id),
		(SELECT count(*) FROM river_job WHERE kind = 'purge_deleted_media')`).Scan(&covers, &jobs); err != nil {
		t.Fatal(err)
	}
	if covers != 1 || jobs != 0 {
		t.Errorf("covers = %d, cleanup jobs = %d; want 1 and 0", covers, jobs)
	}
}

func TestDeleteRefusesBeforeItWaitsForAnEntry(t *testing.T) {
	f := newCoverFixture(t)
	if err := f.deleteWhile(t, f.other, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, f.entry); !errors.Is(err, ErrForbidden) {
		t.Errorf("delete by a user who may not manage the file = %v, want ErrForbidden", err)
	}
	f.requireUnchanged(t)
}

func TestReplaceRefusesBeforeItWaitsForAnEntry(t *testing.T) {
	f := newCoverFixture(t)
	err := f.while(t, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, f.entry, func(ctx context.Context) error {
		_, err := f.store.replaceNow(ctx, f.file, bytes.NewReader(pngOf(t, 8, 6, 9)), 1<<20, f.other)
		return err
	})
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("replace by a user who may not manage the file = %v, want ErrForbidden", err)
	}
}

func TestDeleteGivesUpOnAFileInUse(t *testing.T) {
	f := newCoverFixture(t)
	if err := f.deleteWhile(t, f.uploader, `SELECT 1 FROM media WHERE id = $1 FOR KEY SHARE`, f.file); !errors.Is(err, db.ErrConflict) {
		t.Errorf("delete of a file another write holds = %v, want a conflict", err)
	}
	f.requireUnchanged(t)
	if _, err := f.store.Delete(t.Context(), f.file, f.uploader); err != nil {
		t.Errorf("delete once the file is free: %v", err)
	}
}

func TestDeleteGivesUpWhenTheMediaTableIsLocked(t *testing.T) {
	f := newCoverFixture(t)
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE media IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := f.store.Delete(ctx, f.file, f.uploader); !errors.Is(err, db.ErrConflict) {
		t.Errorf("delete with the media table locked = %v, want a conflict", err)
	}
	if err := tx.Commit(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	f.requireUnchanged(t)
	if _, err := f.store.Delete(t.Context(), f.file, f.uploader); err != nil {
		t.Errorf("delete once the table is free: %v", err)
	}
}

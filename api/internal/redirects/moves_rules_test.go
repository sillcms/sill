package redirects

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/testdb"
)

func TestAMoveLeavesAPatternInCharge(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	for _, m := range movers(t, store) {
		t.Run(m.name, func(t *testing.T) {
			from, to := "from-"+token(), "to-"+token()
			pattern, err := store.Create(t.Context(), Input{SourcePath: m.path(from) + "*", Target: "/", Status: 451}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, manage := range []bool{false, true} {
				err := store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, to, from, manage) })
				if v, ok := errors.AsType[ValidationError](err); !ok || v.Field != "slug" {
					t.Errorf("move onto %s, which %s covers, manage %v: err = %v, want a ValidationError for slug", m.path(from), pattern.Redirect.SourcePath, manage, err)
				}
				if err := store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, from, to, manage) }); err != nil {
					t.Fatalf("move away: %v", err)
				}
				if r, _ := visit(t, store, m.path(from)); r.ID != pattern.Redirect.ID {
					t.Errorf("the rule at %s after a move, manage %v = %s %d to %q, want the 451 at %s", m.path(from), manage, r.SourcePath, r.Status, r.Target, pattern.Redirect.SourcePath)
				}
			}
		})
	}
}

// A pattern save that is still open when a language moves counts too.
func TestALanguageMoveWaitsForAPatternSave(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	slug, id := "covered-"+token(), uuid.New()
	// Registered first, so it runs once the open move no longer holds the lock.
	t.Cleanup(func() {
		if _, err := store.pool.Exec(context.WithoutCancel(t.Context()), `DELETE FROM redirects WHERE id = $1`, id); err != nil {
			t.Error(err)
		}
	})
	begin := func() pgx.Tx {
		tx, err := store.pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
		return tx
	}
	move, save := begin(), begin()
	if _, err := move.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := move.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		VALUES ($1, 'page', $2, 'de', $1, 'Covered', 'published', now())`, uuid.New(), slug); err != nil {
		t.Fatal(err)
	}
	if _, err := lockedRules(t.Context(), save); err != nil {
		t.Fatal(err)
	}
	moved := make(chan error, 1)
	go func() {
		moved <- RecordLanguageMoveTx(t.Context(), move, twoLanguages, []Language{twoLanguages[0], {Code: "de", URLPrefix: "deu"}})
	}()
	untilOneWaits(t, store)
	from := "/de/" + slug + "/"
	if _, err := save.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 451)`, id, from+"*"); err != nil {
		t.Fatal(err)
	}
	if err := save.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	list, err := listAll(t.Context(), move)
	if err != nil {
		t.Fatal(err)
	}
	if r, target, _ := NewTable(list).Lookup(from); r.ID != id {
		t.Errorf("the rule at %s = %s %d to %q, want the 451 at %s*", from, r.SourcePath, r.Status, target, from)
	}
}

// A release publishes several entries in one transaction: one can remove a
// redirect at the language root and the next can move.
func TestTwoReleasesThatDropAHomeRedirectAndMoveAnEntry(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	home := movedEntry(t, store)
	for _, sql := range []string{
		`UPDATE entries SET status = 'published', published_at = now() WHERE id = $1`,
		`INSERT INTO site_language_settings (lang, home_entry_id) VALUES ('en', $1)
			ON CONFLICT (lang) DO UPDATE SET home_entry_id = EXCLUDED.home_entry_id`,
		`DELETE FROM redirects WHERE source_path = '/' AND $1::uuid IS NOT NULL`,
		`INSERT INTO redirects (id, source_path, target, status, entry_id) VALUES ($1, '/', '/elsewhere/', 301, $1)`,
	} {
		if _, err := store.pool.Exec(t.Context(), sql, home); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.WithoutCancel(t.Context()), `DELETE FROM entries WHERE id = $1`, home)
	})
	page := func() EntryRef { return EntryRef{Type: "page", Slug: "page-" + token(), Lang: "en"} }
	drop := func(tx pgx.Tx) error {
		_, err := DropHomeRedirectsTx(t.Context(), tx, declaredPathModel())
		return err
	}
	first, second := movedEntry(t, store), movedEntry(t, store)
	other := make(chan error, 1)
	err := store.inTestTx(t, func(tx pgx.Tx) error {
		if err := drop(tx); err != nil {
			return err
		}
		go func() {
			other <- pgx.BeginFunc(t.Context(), store.pool, func(tx pgx.Tx) error {
				if err := drop(tx); err != nil {
					return err
				}
				return RecordEntryMoveTx(t.Context(), tx, second, page(), page(), true)
			})
		}()
		untilOneWaits(t, store)
		return RecordEntryMoveTx(t.Context(), tx, first, page(), page(), true)
	})
	if err != nil {
		t.Errorf("the first release: %v", err)
	}
	if err := <-other; err != nil {
		t.Errorf("the second release: %v", err)
	}
}

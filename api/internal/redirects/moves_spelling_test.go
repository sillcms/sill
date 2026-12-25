package redirects

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/testdb"
)

// escaped writes the first letter of an address as an escape.
func escaped(address string) string {
	const digits = "0123456789abcdef"
	return "/%" + string(digits[address[1]>>4]) + string(digits[address[1]&15]) + address[2:]
}

// movedEntry and movedTerm insert the row that owns the redirects of a move.
func movedEntry(t *testing.T, s *Store) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title)
		VALUES ($1, 'page', $2, 'en', $1, 'Moving')`, id, "moving-"+token()); err != nil {
		t.Fatal(err)
	}
	return id
}

func movedTerm(t *testing.T, s *Store) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := s.pool.Exec(t.Context(), `INSERT INTO terms (id, taxonomy, lang, slug, name, translation_group)
		VALUES ($1, 'tag', 'en', $2, 'Moving', $1)`, id, "moving-"+token()); err != nil {
		t.Fatal(err)
	}
	return id
}

// A mover changes the address of an entry or a term as its store does.
type mover struct {
	name string
	path func(slug string) string
	move func(ctx context.Context, tx pgx.Tx, from, to string, manage bool) error
}

func movers(t *testing.T, s *Store) []mover {
	langs := []Language{{Code: "en", IsDefault: true}}
	entryID, termID := movedEntry(t, s), movedTerm(t, s)
	page := func(slug string) EntryRef { return EntryRef{Type: "page", Slug: slug, Lang: "en"} }
	tag := func(slug string) string { return TermPath(TermRef{Taxonomy: "tag", Slug: slug, Lang: "en"}, langs) }
	return []mover{
		{"entry", func(slug string) string { return EntryPath(page(slug), langs) },
			func(ctx context.Context, tx pgx.Tx, from, to string, manage bool) error {
				return RecordEntryMoveTx(ctx, tx, entryID, page(from), page(to), manage)
			}},
		{"term", tag, func(ctx context.Context, tx pgx.Tx, from, to string, manage bool) error {
			_, err := RecordTermMoveTx(ctx, tx, termID, tag(from), tag(to), 1, manage)
			return err
		}},
	}
}

func (s *Store) inTestTx(t *testing.T, fn func(tx pgx.Tx) error) error {
	t.Helper()
	return pgx.BeginFunc(t.Context(), s.pool, fn)
}

// visit is what the front door finds at path.
func visit(t *testing.T, s *Store, path string) (Redirect, bool) {
	t.Helper()
	list, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, target, ok := NewTable(list).lookupRequest(path)
	r.Target = target
	return r, ok
}

func TestAMoveLeavesARuleInAnotherSpellingAlone(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	for _, m := range movers(t, store) {
		t.Run(m.name, func(t *testing.T) {
			from, to := "from-"+token(), "to-"+token()
			held, err := store.Create(t.Context(), Input{SourcePath: escaped(m.path(from)), Target: "/", Status: 451}, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, manage := range []bool{false, true} {
				if err := store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, from, to, manage) }); err != nil {
					t.Fatalf("move: %v", err)
				}
				if r, _ := visit(t, store, m.path(from)); r.ID != held.Redirect.ID || r.Status != 451 {
					t.Errorf("the rule at %s after a move, manage %v = %s %d to %q, want the 451 at %s", m.path(from), manage, r.SourcePath, r.Status, r.Target, held.Redirect.SourcePath)
				}
			}

			// Without a rule there, the move still leaves its redirect.
			next := "next-" + token()
			if err := store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, to, next, false) }); err != nil {
				t.Fatalf("move: %v", err)
			}
			if r, _ := visit(t, store, m.path(to)); r.Target != m.path(next) || r.Status != 301 {
				t.Errorf("the rule at %s = %d to %q, want a 301 to %s", m.path(to), r.Status, r.Target, m.path(next))
			}
		})
	}
}

func TestAMoveOntoARuleInAnotherSpellingIsRefused(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	termID := movedTerm(t, store)
	all := append(movers(t, store), mover{"term from a taxonomy without archives", movers(t, store)[1].path,
		func(ctx context.Context, tx pgx.Tx, _, to string, manage bool) error {
			return RecordTermArrivalTx(ctx, tx, termID, TermPath(TermRef{Taxonomy: "tag", Slug: to, Lang: "en"}, []Language{{Code: "en", IsDefault: true}}), manage)
		}})
	for _, m := range all {
		t.Run(m.name, func(t *testing.T) {
			from, to := "from-"+token(), "to-"+token()
			held, err := store.Create(t.Context(), Input{SourcePath: escaped(m.path(to)), Target: "/elsewhere/", Status: 302}, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, from, to, false) })
			if v, ok := errors.AsType[ValidationError](err); !ok || v.Field != "slug" {
				t.Errorf("move onto %s, which %s holds: err = %v, want a ValidationError for slug", m.path(to), held.Redirect.SourcePath, err)
			}
			if r, _ := visit(t, store, m.path(to)); r.ID != held.Redirect.ID {
				t.Errorf("the refused move changed the rule at %s: %+v", m.path(to), r)
			}

			// Whoever may manage redirects takes the address over, as from an equal source.
			if err := store.inTestTx(t, func(tx pgx.Tx) error { return m.move(t.Context(), tx, from, to, true) }); err != nil {
				t.Fatalf("move by a redirect manager: %v", err)
			}
			if r, ok := visit(t, store, m.path(to)); ok {
				t.Errorf("%s still hides the page at %s", r.SourcePath, m.path(to))
			}
		})
	}
}

func TestADeletedTermLeavesARuleInAnotherSpellingAlone(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	termID, address := movedTerm(t, store), "/tag/gone-"+token()+"/"
	held, err := store.Create(t.Context(), Input{SourcePath: escaped(address), Target: "/", Status: 451}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var recorded bool
	if err := store.inTestTx(t, func(tx pgx.Tx) (err error) {
		recorded, err = RecordTermDeleteTx(t.Context(), tx, termID, address, "/blog/", true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if r, _ := visit(t, store, address); recorded || r.ID != held.Redirect.ID {
		t.Errorf("the rule at %s after the delete = %s %d to %q, recorded %v; want the 451 at %s", address, r.SourcePath, r.Status, r.Target, recorded, held.Redirect.SourcePath)
	}
}

func TestALanguageMoveFindsRulesInAnotherSpelling(t *testing.T) {
	tx, err := testPool(t).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := tx.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('de', 'de') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	slug, held := "kept-"+token(), uuid.New()
	if _, err := tx.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
		VALUES ($1, 'page', $2, 'de', $1, 'Kept', 'published', now())`, uuid.New(), slug); err != nil {
		t.Fatal(err)
	}
	from, to := "/de/"+slug+"/", "/deu/"+slug+"/"
	if _, err := tx.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status)
		VALUES ($1, $2, '/', 451), ($3, $4, '/', 302)`, held, escaped(from), uuid.New(), escaped(to)); err != nil {
		t.Fatal(err)
	}
	if err := RecordLanguageMoveTx(t.Context(), tx, twoLanguages, []Language{twoLanguages[0], {Code: "de", URLPrefix: "deu"}}); err != nil {
		t.Fatal(err)
	}
	list, err := listAll(t.Context(), tx)
	if err != nil {
		t.Fatal(err)
	}
	table := NewTable(list)
	if r, target, _ := table.Lookup(from); r.ID != held {
		t.Errorf("the rule at %s = %s %d to %q, want the 451 that was there", from, r.SourcePath, r.Status, target)
	}
	if r, _, ok := table.Lookup(to); ok {
		t.Errorf("%s still hides the page at %s", r.SourcePath, to)
	}
}

// untilOneWaits returns once a transaction waits for a lock that another has.
func untilOneWaits(t *testing.T, s *Store) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := s.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no transaction waited for the other")
		}
	}
}

// A redirect save that is still open when the entry moves counts too.
func TestAMoveWaitsForARedirectSave(t *testing.T) {
	store := NewStore(testPool(t), &testdb.Notifier{})
	for _, m := range movers(t, store) {
		t.Run(m.name, func(t *testing.T) {
			from, to := "from-"+token(), "to-"+token()
			save, err := store.pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = save.Rollback(context.WithoutCancel(t.Context())) }()
			if _, err := lockedRules(t.Context(), save); err != nil {
				t.Fatal(err)
			}
			moved := make(chan error, 1)
			go func() {
				moved <- pgx.BeginFunc(t.Context(), store.pool, func(tx pgx.Tx) error { return m.move(t.Context(), tx, from, to, false) })
			}()
			untilOneWaits(t, store)
			id, source := uuid.New(), escaped(m.path(from))
			if _, err := save.Exec(t.Context(), `INSERT INTO redirects (id, source_path, target, status) VALUES ($1, $2, '/', 451)`, id, source); err != nil {
				t.Fatal(err)
			}
			if err := save.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-moved; err != nil {
				t.Fatalf("move: %v", err)
			}
			if r, _ := visit(t, store, m.path(from)); r.ID != id {
				t.Errorf("the rule at %s = %s %d, want the 451 at %s", m.path(from), r.SourcePath, r.Status, source)
			}
		})
	}
}

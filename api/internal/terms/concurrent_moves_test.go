package terms_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

func TestMergesAtTheSameMoment(t *testing.T) {
	pool := testdb.Open(t)
	addLanguage(t, pool, "de")
	store := terms.NewStore(pool, &testdb.Notifier{})
	create := func(in terms.Input) uuid.UUID { return createTerm(t, store, in).ID }
	tag := func(name string) uuid.UUID { return create(tagInput(uniqueSlug(name), "en")) }
	category := func(name string, parent *uuid.UUID) uuid.UUID {
		in := validInput(uniqueSlug(name), "en")
		in.ParentID = parent
		return create(in)
	}
	merge := func(id, into uuid.UUID) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := store.Merge(ctx, id, into, true)
			return err
		}
	}
	for name, pair := range map[string]func() [2]func(context.Context) error{
		"merges of unrelated terms": func() [2]func(context.Context) error {
			return [2]func(context.Context) error{merge(tag("a"), tag("b")), merge(tag("c"), tag("d"))}
		},
		"merges into one term": func() [2]func(context.Context) error {
			kept := tag("kept")
			return [2]func(context.Context) error{merge(tag("a"), kept), merge(tag("b"), kept)}
		},
		"merges of a parent and its child": func() [2]func(context.Context) error {
			parent := category("parent", nil)
			return [2]func(context.Context) error{merge(parent, category("other", nil)), merge(category("child", &parent), category("next", nil))}
		},
		"merges of two translations": func() [2]func(context.Context) error {
			en := createTerm(t, store, tagInput(uniqueSlug("en"), "en"))
			in := tagInput(uniqueSlug("de"), "de")
			in.TranslationGroup = &en.TranslationGroup
			return [2]func(context.Context) error{merge(en.ID, tag("kept")), merge(create(in), create(tagInput(uniqueSlug("kept"), "de")))}
		},
		"a merge and a rename of its child": func() [2]func(context.Context) error {
			parent := category("parent", nil)
			child := category("child", &parent)
			return [2]func(context.Context) error{
				merge(parent, category("kept", nil)),
				func(ctx context.Context) error {
					in := validInput(uniqueSlug("renamed"), "en")
					_, _, err := store.Update(ctx, child, in, true)
					return err
				},
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			failed := 0
			var first error
			for range 20 {
				for _, err := range atTheSameMoment(t, pair()) {
					if err != nil {
						failed++
						first = err
					}
				}
			}
			if failed > 0 {
				t.Errorf("%d of 40 writes failed, such as: %v", failed, first)
			}
		})
	}
}

func atTheSameMoment(t *testing.T, writes [2]func(context.Context) error) [2]error {
	t.Helper()
	var errs [2]error
	var ready, done sync.WaitGroup
	ready.Add(2)
	for i, write := range writes {
		done.Go(func() {
			ready.Done()
			ready.Wait()
			if err := write(t.Context()); err != nil {
				errs[i] = fmt.Errorf("write %d: %w", i+1, err)
			}
		})
	}
	done.Wait()
	return errs
}

// readCounter counts the queries that read the redirects.
type readCounter struct{ reads atomic.Int64 }

func (c *readCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(q.SQL, "SELECT") && strings.Contains(q.SQL, "FROM redirects") {
		c.reads.Add(1)
	}
	return ctx
}

func (c *readCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestATermMoveReadsTheRedirectsOnce(t *testing.T) {
	pool := testdb.Open(t)
	counter := &readCounter{}
	config := pool.Config()
	config.ConnConfig.Tracer = counter
	counted, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(counted.Close)
	store := terms.NewStore(counted, &testdb.Notifier{})
	readsFor := func(posts int) int64 {
		term := createTerm(t, store, tagInput(uniqueSlug("paged"), "en"))
		if _, err := pool.Exec(t.Context(), `WITH posts AS (
				INSERT INTO entries (id, type, slug, lang, translation_group, title, status, published_at)
				SELECT id, 'post', id::text, 'en', id, 'Post', 'published', now() FROM (SELECT gen_random_uuid() AS id FROM generate_series(1, $2)) AS ids
				RETURNING id
			) INSERT INTO entry_terms (entry_id, term_id) SELECT id, $1 FROM posts`, term.ID, posts); err != nil {
			t.Fatal(err)
		}
		counter.reads.Store(0)
		if _, _, err := store.Update(t.Context(), term.ID, tagInput(uniqueSlug("renamed"), "en"), false); err != nil {
			t.Fatal(err)
		}
		return counter.reads.Load()
	}
	if one, many := readsFor(0), readsFor(5*redirects.ArchivePageSize); one == 0 || many != one {
		t.Errorf("a term with one archive page reads the redirects %d times, one with five pages %d times; want the same", one, many)
	}
}

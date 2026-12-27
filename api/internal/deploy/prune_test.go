package deploy

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

func countPurgeGenerations(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM purge_generations`).Scan(&n); err != nil {
		t.Fatalf("count purge generations: %v", err)
	}
	return n
}

func TestPurgeGenerationsStayBoundedAcrossDeletesOfOneTag(t *testing.T) {
	pool := testPool(t)
	suffix := uuid.NewString()[:8]
	// Deleting one media file purges these two tags each time.
	tags := []string{"media:" + suffix, "media-file:" + suffix}
	seedTags(t, pool, tags...)
	before := countPurgeGenerations(t, pool)
	for range 100 {
		seedTags(t, pool, tags...)
	}
	if after := countPurgeGenerations(t, pool); after != before {
		t.Fatalf("purge generation rows = %d after 100 more deletes of the same tags, want %d", after, before)
	}
}

func TestPrunePurgeGenerationsKeepsTheNewest(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	const keep = 5
	var newest string
	for i := range 3 * keep {
		newest = "entry:prune-" + suffix + "-" + strconv.Itoa(i)
		seedTags(t, pool, newest)
	}
	latest, err := LatestPurgeGeneration(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := PrunePurgeGenerations(ctx, pool, keep, PurgeGenerationsBatch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countPurgeGenerations(t, pool); n != keep {
		t.Fatalf("purge generation rows = %d after pruning, want %d", n, keep)
	}
	generations, err := ReadPurgeGenerations(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	var kept uint64
	for _, g := range generations {
		if g.Tag == newest {
			kept = g.Generation
		}
	}
	if kept != latest {
		t.Fatalf("newest tag generation after pruning = %d, want the latest %d", kept, latest)
	}

	// A second prune with nothing past the limit deletes nothing.
	if n, err := PrunePurgeGenerations(ctx, pool, keep, PurgeGenerationsBatch); err != nil || n != 0 {
		t.Fatalf("second prune deleted %d rows (err %v), want 0", n, err)
	}
	if _, err := PrunePurgeGenerations(ctx, pool, 0, PurgeGenerationsBatch); err == nil {
		t.Fatal("prune keeping 0 rows succeeded, want an error")
	}
}

func TestPrunePurgeGenerationsKeepsTheNewestThousand(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	prefix := "entry:thousand-" + suffix + "-"
	const kept = 1000
	const rows = kept + 1
	if _, err := pool.Exec(ctx, `WITH tick AS (
			UPDATE purge_generation_state SET generation = generation + $2 WHERE id = true RETURNING generation
		)
		INSERT INTO purge_generations (tag, generation)
		SELECT $1 || n::text, tick.generation - $2 + n
		FROM generate_series(1, $2) AS gs(n), tick`, prefix, rows); err != nil {
		t.Fatalf("seed purge generations: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.WithoutCancel(t.Context()), `DELETE FROM purge_generations WHERE tag LIKE $1`, prefix+"%"); err != nil {
			t.Errorf("remove thousand-row fixture: %v", err)
		}
	})

	if _, err := PrunePurgeGenerations(ctx, pool, PurgeGenerationsKept, PurgeGenerationsBatch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countPurgeGenerations(t, pool); n != kept {
		t.Fatalf("purge generation rows = %d after pruning, want %d", n, kept)
	}
	oldest := prefix + "1"
	firstKept := prefix + "2"
	var oldestExists, firstKeptExists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM purge_generations WHERE tag = $1),
		EXISTS (SELECT 1 FROM purge_generations WHERE tag = $2)`, oldest, firstKept).Scan(&oldestExists, &firstKeptExists); err != nil {
		t.Fatal(err)
	}
	if oldestExists || !firstKeptExists {
		t.Fatalf("oldest row kept = %v, first row in the newest thousand kept = %v; want false, true", oldestExists, firstKeptExists)
	}
}

func TestPrunePurgeGenerationsClearsABacklogInBatches(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	const keep, batch = 3, 4
	backlog := make([]string, 0, 4*batch)
	for i := range 4 * batch {
		backlog = append(backlog, "entry:backlog-"+suffix+"-"+strconv.Itoa(i))
	}
	seedTags(t, pool, backlog...)
	for i := range keep {
		seedTags(t, pool, "entry:backlog-new-"+suffix+"-"+strconv.Itoa(i))
	}

	before := countPurgeGenerations(t, pool)
	selected, n, err := prunePurgeGenerationsBatch(ctx, pool, keep, batch)
	if err != nil {
		t.Fatal(err)
	}
	if selected != batch || n != batch || countPurgeGenerations(t, pool) != before-batch {
		t.Fatalf("one batch deleted %d rows, want %d", n, batch)
	}

	if _, err := PrunePurgeGenerations(ctx, pool, keep, batch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countPurgeGenerations(t, pool); n != keep {
		t.Fatalf("purge generation rows = %d after pruning a backlog of %d, want %d", n, before, keep)
	}
}

func TestPrunePurgeGenerationsDoesNotDeadlockAnOppositeUpsert(t *testing.T) {
	pool := testPool(t)
	suffix := uuid.NewString()[:8]
	firstWritten := "entry:deadlock-" + suffix + "-Z"
	secondWritten := "entry:deadlock-" + suffix + "-a"
	kept := "entry:deadlock-" + suffix + "-keep"
	// The test database collation puts secondWritten before firstWritten; ctid
	// order and the byte order uniqueTags uses put firstWritten first. A writer
	// that does not order by tag therefore takes the pair opposite one that does.
	// https://github.com/sillcms/sill/issues/399

	// Row locks are too quick to overlap without help. The trigger makes each
	// statement hold its rows long enough for the other to wait on them.
	if _, err := pool.Exec(t.Context(), `CREATE OR REPLACE FUNCTION test_slow_purge_generation_row() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM pg_sleep(0.2);
			IF TG_OP = 'UPDATE' THEN
				RETURN NEW;
			END IF;
			RETURN OLD;
		END
		$$`); err != nil {
		t.Fatalf("create slow-row function: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `DROP TRIGGER IF EXISTS test_slow_purge_generation_row ON purge_generations`); err != nil {
		t.Fatalf("drop old slow-row trigger: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `CREATE TRIGGER test_slow_purge_generation_row
		BEFORE UPDATE OR DELETE ON purge_generations
		FOR EACH ROW EXECUTE FUNCTION test_slow_purge_generation_row()`); err != nil {
		t.Fatalf("create slow-row trigger: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx := context.WithoutCancel(t.Context())
		if _, err := pool.Exec(cleanupCtx, `DROP TRIGGER IF EXISTS test_slow_purge_generation_row ON purge_generations`); err != nil {
			t.Errorf("drop slow-row trigger: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DROP FUNCTION IF EXISTS test_slow_purge_generation_row()`); err != nil {
			t.Errorf("drop slow-row function: %v", err)
		}
	})

	tests := []struct {
		name string
		tags []string
	}{
		{name: "upsert input reverse ctid order", tags: []string{secondWritten, firstWritten}},
		{name: "upsert input in ctid order", tags: []string{firstWritten, secondWritten}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			// Start from an empty heap, so writing Z before a puts the rows' ctid
			// order opposite their database tag order.
			if _, err := pool.Exec(ctx, `TRUNCATE purge_generations`); err != nil {
				t.Fatalf("truncate purge generations: %v", err)
			}
			seedTags(t, pool, firstWritten)
			seedTags(t, pool, secondWritten)
			seedTags(t, pool, kept)

			start := make(chan struct{})
			saveDone := make(chan error, 1)
			pruneDone := make(chan error, 1)
			go func() {
				tx, err := pool.Begin(ctx)
				if err != nil {
					saveDone <- err
					return
				}
				defer func() { _ = tx.Rollback(ctx) }()
				<-start
				if err := RecordTagsTx(ctx, tx, tt.tags); err != nil {
					saveDone <- err
					return
				}
				saveDone <- tx.Commit(ctx)
			}()
			go func() {
				<-start
				_, _, err := prunePurgeGenerationsBatch(ctx, pool, 1, 2)
				pruneDone <- err
			}()
			close(start)

			saveErr, pruneErr := <-saveDone, <-pruneDone
			if db.SQLState(saveErr) == "40P01" || db.SQLState(pruneErr) == "40P01" {
				t.Fatalf("prune and save deadlocked: save = %v, prune = %v", saveErr, pruneErr)
			}
			if saveErr != nil {
				t.Fatalf("save: %v", saveErr)
			}
			if pruneErr != nil {
				t.Fatalf("prune: %v", pruneErr)
			}
		})
	}
}

func TestPrunePurgeGenerationsKeepsGoingWhenAnUpsertSkipsARow(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	const keep, batch = 3, 4
	// The first batch selects tags 1 to 4 and leaves tag 0 for a second one.
	tags := make([]string, 0, keep+batch+1)
	for i := range keep + batch + 1 {
		tags = append(tags, "entry:interleave-"+suffix+"-"+strconv.Itoa(i))
		seedTags(t, pool, tags[i])
	}
	upserted := tags[2]

	// Hold an upsert of a selected tag open, so the batch waits on that row
	// and, once the upsert commits, skips the old ctid.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := RecordTagsTx(ctx, tx, []string{upserted}); err != nil {
		t.Fatalf("record tags: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := PrunePurgeGenerations(ctx, pool, keep, batch)
		done <- err
	}()
	waitForPruneToBlock(t, pool)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("prune: %v", err)
	}

	if n := countPurgeGenerations(t, pool); n != keep {
		t.Fatalf("purge generation rows = %d after a prune with an upsert during its first batch, want %d", n, keep)
	}
	generations, err := ReadPurgeGenerations(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(generations, func(g PurgeGeneration) bool { return g.Tag == upserted }) {
		t.Fatalf("upserted tag %q was pruned, want it kept as the newest", upserted)
	}
}

// waitForPruneToBlock waits until a prune statement is waiting on a row lock.
func waitForPruneToBlock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting bool
		err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'SELECT ctid::text FROM purge_generations%')`).Scan(&waiting)
		if err != nil {
			t.Fatalf("read pg_stat_activity: %v", err)
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("prune never waited on the upserted row")
}

func TestPrunePurgeGenerationsCapsRowsThatShareAGeneration(t *testing.T) {
	pool := testPool(t)
	ctx := t.Context()
	suffix := uuid.NewString()[:8]
	const keep = 5
	// One bulk write gives all its tags the same generation.
	bulk := make([]string, 0, 3*keep)
	for i := range 3 * keep {
		bulk = append(bulk, "entry:bulk-"+suffix+"-"+strconv.Itoa(i))
	}
	seedTags(t, pool, bulk...)

	if _, err := PrunePurgeGenerations(ctx, pool, keep, PurgeGenerationsBatch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countPurgeGenerations(t, pool); n != keep {
		t.Fatalf("purge generation rows = %d after pruning one bulk write, want %d", n, keep)
	}
}

func TestPurgeGenerationsAreIndexedByGeneration(t *testing.T) {
	pool := testPool(t)
	var def string
	err := pool.QueryRow(t.Context(), `SELECT indexdef FROM pg_indexes
		WHERE tablename = 'purge_generations' AND indexname = 'purge_generations_generation_tag_idx'`).Scan(&def)
	if err != nil {
		t.Fatalf("purge_generations_generation_tag_idx: %v", err)
	}
	if !strings.Contains(def, "(generation, tag)") {
		t.Fatalf("index = %q, want it on (generation, tag)", def)
	}
}

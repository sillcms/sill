package deploy

import (
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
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
	n, err := prunePurgeGenerationsBatch(ctx, pool, keep, batch)
	if err != nil {
		t.Fatal(err)
	}
	if n != batch || countPurgeGenerations(t, pool) != before-batch {
		t.Fatalf("one batch deleted %d rows, want %d", n, batch)
	}

	if _, err := PrunePurgeGenerations(ctx, pool, keep, batch); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if n := countPurgeGenerations(t, pool); n != keep {
		t.Fatalf("purge generation rows = %d after pruning a backlog of %d, want %d", n, before, keep)
	}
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

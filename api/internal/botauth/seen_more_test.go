package botauth_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/botauth"
	"gocms/api/internal/testdb"
)

func listAll(t *testing.T, s *botauth.SeenStore) map[string]botauth.SeenBot {
	t.Helper()
	list, err := s.List(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]botauth.SeenBot{}
	for _, b := range list {
		out[b.Agent+"/"+b.KeyID] = b
	}
	return out
}

func TestSeenStoreRestoresAFailedBatchOnTheSameStore(t *testing.T) {
	pool := testdb.Open(t)
	down, err := pgxpool.New(t.Context(), pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	down.Close()
	store := botauth.NewSeenStore(down)
	bot := botauth.Bot{KeyID: "kid-down", Agent: "agent.example"}
	store.Record(bot, botauth.TreatmentServed)
	if err := store.Flush(t.Context()); err == nil {
		t.Fatal("Flush on a closed pool returned nil")
	}
	store.Record(bot, botauth.TreatmentServed) // arrives while the failed batch waits

	store.SetPool(pool)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, store)["agent.example/kid-down"]; got.Count != 2 {
		t.Fatalf("row = %+v, want both hits", got)
	}
}

func TestSeenStoreRetriesAFailedBatchWithNoNewTraffic(t *testing.T) {
	pool := testdb.Open(t)
	down, err := pgxpool.New(t.Context(), pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	down.Close()
	store := botauth.NewSeenStore(down)
	store.Record(botauth.Bot{KeyID: "kid-quiet", Agent: "agent.example"}, botauth.TreatmentServed)
	if err := store.Flush(t.Context()); err == nil {
		t.Fatal("Flush on a closed pool returned nil")
	}
	store.SetPool(pool)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, store)["agent.example/kid-quiet"]; got.Count != 1 {
		t.Fatalf("row = %+v, want the failed batch saved", got)
	}
}

func TestSeenStoreDropsABatchPastTheRetryWindow(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	t0 := time.Now()
	store.SetNow(func() time.Time { return t0 })
	store.Record(botauth.Bot{KeyID: "kid-late", Agent: "agent.example"}, botauth.TreatmentServed)
	store.TakeBatch()
	// The write landed but its answer was lost, and its receipt was pruned.
	if err := store.WriteInFlight(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM signed_bot_flushes`); err != nil {
		t.Fatal(err)
	}
	store.SetNow(func() time.Time { return t0.Add(botauth.RetryWindow + time.Minute) })
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := listAll(t, store)["agent.example/kid-late"]; got.Count != 1 {
		t.Fatalf("count = %d, want 1: the expired batch was added again", got.Count)
	}
	if store.InFlight() {
		t.Fatal("the expired batch is still in flight")
	}
}

func TestSeenStoreCountsARetriedBatchOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	store.Record(botauth.Bot{KeyID: "kid", Agent: "agent.example"}, botauth.TreatmentServed)
	store.TakeBatch()
	// The first write landed but its answer was lost; the retry sends the same batch.
	for range 2 {
		if err := store.WriteInFlight(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := listAll(t, store)["agent.example/kid"]; got.Count != 1 {
		t.Fatalf("count = %d, want 1", got.Count)
	}
}

func TestSeenStoreCapCoversPendingAndTheBatchInFlight(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	for i := range 600 {
		store.Record(botauth.Bot{KeyID: fmt.Sprint("a", i), Agent: "x.example"}, botauth.TreatmentServed)
	}
	store.TakeBatch() // 600 now wait for a write
	for i := range 600 {
		store.Record(botauth.Bot{KeyID: fmt.Sprint("b", i), Agent: "x.example"}, botauth.TreatmentServed)
	}
	if got := store.PendingLen(); got != botauth.MaxUnsavedBots-600 {
		t.Fatalf("pending = %d, want %d", got, botauth.MaxUnsavedBots-600)
	}
	store.Record(botauth.Bot{KeyID: "b0", Agent: "x.example"}, botauth.TreatmentServed) // a known id still counts
	if got := store.PendingCount("x.example", "b0"); got != 2 {
		t.Fatalf("known bot count = %d, want 2", got)
	}
}

func TestSeenStoreCapCountsABotInFlightOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	for i := range botauth.MaxUnsavedBots - 1 {
		store.Record(botauth.Bot{KeyID: fmt.Sprint("a", i), Agent: "x.example"}, botauth.TreatmentServed)
	}
	store.TakeBatch() // 999 in flight, none pending
	store.Record(botauth.Bot{KeyID: "a0", Agent: "x.example"}, botauth.TreatmentServed)
	if got := store.PendingCount("x.example", "a0"); got != 1 {
		t.Fatalf("in-flight bot count = %d, want 1", got)
	}
	// a0 is in both maps and takes one slot, so one new bot still fits.
	store.Record(botauth.Bot{KeyID: "new1", Agent: "x.example"}, botauth.TreatmentServed)
	store.Record(botauth.Bot{KeyID: "new2", Agent: "x.example"}, botauth.TreatmentServed)
	if store.PendingCount("x.example", "new1") != 1 || store.PendingCount("x.example", "new2") != 0 {
		t.Fatalf("pending = %d, want a0 and new1 only", store.PendingLen())
	}
	// At the cap, a bot in flight but not pending is still counted.
	store.Record(botauth.Bot{KeyID: "a1", Agent: "x.example"}, botauth.TreatmentServed)
	if got := store.PendingCount("x.example", "a1"); got != 1 {
		t.Fatalf("in-flight bot at the cap count = %d, want 1", got)
	}
}

func TestSeenStoreMergesARequestRecordedLateByItsTime(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	bot := botauth.Bot{KeyID: "kid", Agent: "agent.example"}
	t0 := time.Now().Add(-time.Hour)
	store.SetNow(func() time.Time { return t0.Add(time.Minute) })
	store.Record(bot, botauth.TreatmentRefused)
	store.SetNow(func() time.Time { return t0 }) // an earlier request takes the lock second
	store.Record(bot, botauth.TreatmentServed)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := listAll(t, store)["agent.example/kid"]
	if got.LastTreatment != botauth.TreatmentRefused || got.Count != 2 ||
		!got.FirstSeen.Equal(t0.Truncate(time.Microsecond)) || !got.LastSeen.Equal(t0.Add(time.Minute).Truncate(time.Microsecond)) {
		t.Fatalf("row = %+v, want first_seen t0, last_seen t0+1m and refused", got)
	}
}

func TestSeenStoreKeysByDirectoryHost(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	store.Record(botauth.Bot{KeyID: "same", Agent: "real.example"}, botauth.TreatmentServed)
	store.Record(botauth.Bot{KeyID: "same", Agent: "fake.example"}, botauth.TreatmentRefused)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := listAll(t, store)
	if len(rows) != 2 || rows["real.example/same"].LastTreatment != botauth.TreatmentServed || rows["fake.example/same"].LastTreatment != botauth.TreatmentRefused {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestSeenStoreOlderFlushDoesNotOverwriteTheNewerTreatment(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	bot := botauth.Bot{KeyID: "kid", Agent: "agent.example"}
	t0 := time.Now().Add(-time.Hour)
	store.SetNow(func() time.Time { return t0.Add(time.Minute) })
	store.Record(bot, botauth.TreatmentRefused) // newer, flushed first by the other front door
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	store.SetNow(func() time.Time { return t0 })
	store.Record(bot, botauth.TreatmentServed) // older batch arrives late
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := listAll(t, store)["agent.example/kid"]
	if got.LastTreatment != botauth.TreatmentRefused || got.Count != 2 || !got.LastSeen.Equal(t0.Add(time.Minute).Truncate(time.Microsecond)) || !got.FirstSeen.Equal(t0.Truncate(time.Microsecond)) {
		t.Fatalf("row = %+v", got)
	}
}

func TestSeenStoreCapsRowsAndHidesOldRows(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment)
		SELECT 'a.example', 'k' || n, now(), now() - n * interval '1 second', 1, 'served' FROM generate_series(1, $1::int) n`, botauth.MaxSeenRows+5); err != nil {
		t.Fatal(err)
	}
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	var oldest bool
	if err := pool.QueryRow(t.Context(), `SELECT count(*), bool_or(key_id = 'k'||$1::int) FROM signed_bots`, botauth.MaxSeenRows+5).Scan(&n, &oldest); err != nil {
		t.Fatal(err)
	}
	if n != botauth.MaxSeenRows || oldest {
		t.Fatalf("rows = %d, oldest kept = %v, want %d and the oldest gone", n, oldest, botauth.MaxSeenRows)
	}
}

func TestSeenStoreListHidesRowsPastThirtyDays(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	// Two rows, fewer than the list limit, and no flush, so only List's own
	// cutoff can hide the old one.
	if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment) VALUES
		('a.example', 'old', now() - interval '31 days', now() - interval '31 days', 1, 'served'),
		('a.example', 'new', now(), now(), 1, 'served')`); err != nil {
		t.Fatal(err)
	}
	rows := listAll(t, store)
	if _, ok := rows["a.example/old"]; ok || len(rows) != 1 {
		t.Fatalf("rows = %+v, want only the recent row", rows)
	}
}

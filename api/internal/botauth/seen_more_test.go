package botauth_test

import (
	"context"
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
		store.Record(botauth.Bot{KeyID: "k", Agent: fmt.Sprint("a", i, ".example")}, botauth.TreatmentServed)
	}
	store.TakeBatch() // 600 now wait for a write
	for i := range 600 {
		store.Record(botauth.Bot{KeyID: "k", Agent: fmt.Sprint("b", i, ".example")}, botauth.TreatmentServed)
	}
	if got := store.PendingLen(); got != botauth.MaxUnsavedBots-600 {
		t.Fatalf("pending = %d, want %d", got, botauth.MaxUnsavedBots-600)
	}
	store.Record(botauth.Bot{KeyID: "k", Agent: "b0.example"}, botauth.TreatmentServed) // a known id still counts
	if got := store.PendingCount("b0.example", "k"); got != 2 {
		t.Fatalf("known bot count = %d, want 2", got)
	}
}

func TestSeenStoreCapCountsABotInFlightOnce(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	for i := range botauth.MaxUnsavedBots - 1 {
		store.Record(botauth.Bot{KeyID: "k", Agent: fmt.Sprint("a", i, ".example")}, botauth.TreatmentServed)
	}
	store.TakeBatch() // 999 in flight, none pending
	store.Record(botauth.Bot{KeyID: "k", Agent: "a0.example"}, botauth.TreatmentServed)
	if got := store.PendingCount("a0.example", "k"); got != 1 {
		t.Fatalf("in-flight bot count = %d, want 1", got)
	}
	// a0 is in both maps and takes one slot, so one new bot still fits.
	store.Record(botauth.Bot{KeyID: "k", Agent: "new1.example"}, botauth.TreatmentServed)
	store.Record(botauth.Bot{KeyID: "k", Agent: "new2.example"}, botauth.TreatmentServed)
	if store.PendingCount("new1.example", "k") != 1 || store.PendingCount("new2.example", "k") != 0 {
		t.Fatalf("pending = %d, want a0 and new1 only", store.PendingLen())
	}
	// At the cap, a bot in flight but not pending is still counted.
	store.Record(botauth.Bot{KeyID: "k", Agent: "a1.example"}, botauth.TreatmentServed)
	if got := store.PendingCount("a1.example", "k"); got != 1 {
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
		SELECT 'a' || n || '.example', 'k' || n, now(), now() - n * interval '1 second', 1, 'served' FROM generate_series(1, $1::int) n`, botauth.MaxSeenRows+5); err != nil {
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

// tableRows reads signed_bots itself, with no filter.
func tableRows(t *testing.T, pool *pgxpool.Pool) map[string]bool {
	t.Helper()
	var names []string
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(array_agg(agent || '/' || key_id), '{}') FROM signed_bots`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func TestSeenStoreCapsTheUnsavedBotsOfOneHost(t *testing.T) {
	store := botauth.NewSeenStore(testdb.Open(t))
	for i := range 10 {
		store.Record(botauth.Bot{KeyID: fmt.Sprint("a", i), Agent: "flood.example"}, botauth.TreatmentServed)
	}
	store.TakeBatch()
	for i := range 100 {
		store.Record(botauth.Bot{KeyID: fmt.Sprint("b", i), Agent: "flood.example"}, botauth.TreatmentServed)
	}
	if got := store.PendingLen(); got != botauth.MaxHostBots-10 {
		t.Fatalf("pending bots of one host = %d with 10 in flight, want %d", got, botauth.MaxHostBots-10)
	}
	store.Record(botauth.Bot{KeyID: "a0", Agent: "flood.example"}, botauth.TreatmentServed)
	store.Record(botauth.Bot{KeyID: "k", Agent: "real.example"}, botauth.TreatmentServed)
	if store.PendingCount("flood.example", "a0") != 1 || store.PendingCount("real.example", "k") != 1 {
		t.Fatal("a bot already counted, or another host's bot, was dropped")
	}
}

func TestSeenStoreKeepsTheNewestRowsOfOneHost(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment)
		SELECT 'flood.example', 'k' || n, now(), now() - n * interval '1 minute', 5, 'served' FROM generate_series(1, 40) n
		UNION ALL SELECT 'real.example', 'k', now(), now() - interval '1 day', 1, 'served'`); err != nil {
		t.Fatal(err)
	}
	if err := botauth.NewSeenStore(pool).Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := tableRows(t, pool)
	if len(rows) != botauth.MaxHostBots+1 || !rows["real.example/k"] || !rows["flood.example/k1"] || rows[fmt.Sprint("flood.example/k", botauth.MaxHostBots+1)] {
		t.Fatalf("%d rows, want the %d newest of one host and the other host's row: %v", len(rows), botauth.MaxHostBots, rows)
	}
}

func TestSeenStoreEvictsBotsSeenOnceFirst(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment)
		SELECT 'a' || n || '.example', 'k', now(), now() - n * interval '1 second', 1, 'served' FROM generate_series(1, $1::int) n
		UNION ALL SELECT 'real.example', 'k', now(), now() - interval '1 day', 2, 'served'`, botauth.MaxSeenRows); err != nil {
		t.Fatal(err)
	}
	if err := botauth.NewSeenStore(pool).Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := tableRows(t, pool)
	if len(rows) != botauth.MaxSeenRows || !rows["real.example/k"] || rows[fmt.Sprintf("a%d.example/k", botauth.MaxSeenRows)] {
		t.Fatalf("%d rows, regular bot kept = %v, want the oldest bot seen once gone instead", len(rows), rows["real.example/k"])
	}
}

// Another front door refreshes a row after the prune chose it and before the
// prune deletes it.
func TestSeenStorePruneKeepsARowRefreshedMeanwhile(t *testing.T) {
	for name, seed := range map[string]string{
		"expired": `SELECT 'real.example', 'victim', now() - interval '31 days', now() - interval '31 days', 1, 'served'`,
		"over the host cap": `SELECT 'real.example', CASE n WHEN 17 THEN 'victim' ELSE 'k' || n END, now(), now() - n * interval '1 minute', 1, 'served'
			FROM generate_series(1, 17) n`,
		"over the table cap": `SELECT CASE n WHEN 10001 THEN 'real.example' ELSE 'a' || n || '.example' END, 'victim', now(), now() - n * interval '1 second', 1, 'served'
			FROM generate_series(1, 10001) n`,
	} {
		t.Run(name, func(t *testing.T) {
			pool := testdb.Open(t)
			if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment) `+seed); err != nil {
				t.Fatal(err)
			}
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
			if _, err := tx.Exec(t.Context(), `UPDATE signed_bots SET last_seen = now() WHERE agent = 'real.example' AND key_id = 'victim'`); err != nil {
				t.Fatal(err)
			}
			var pid int
			if err := tx.QueryRow(t.Context(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				t.Fatal(err)
			}
			flushed := make(chan error, 1)
			go func() { flushed <- botauth.NewSeenStore(pool).Flush(t.Context()) }()
			for blocked, deadline := false, time.Now().Add(10*time.Second); !blocked; time.Sleep(5 * time.Millisecond) {
				if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
					WHERE datname = current_database() AND $1::int = ANY (pg_blocking_pids(pid)))`, pid).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if !blocked && time.Now().After(deadline) {
					t.Fatal("the prune never waited for the refreshed row")
				}
			}
			if err := tx.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := <-flushed; err != nil {
				t.Fatal(err)
			}
			if !tableRows(t, pool)["real.example/victim"] {
				t.Fatal("the prune deleted a row that was refreshed before the delete")
			}
		})
	}
}

func TestSeenStorePrunesOnlyAfterAWriteOrAnHour(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	now := time.Now()
	store.SetNow(func() time.Time { return now })
	flush := func() {
		t.Helper()
		if err := store.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	addExpired := func() {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (agent, key_id, first_seen, last_seen, hits, last_treatment)
			VALUES ('old.example', 'k', now() - interval '40 days', now() - interval '40 days', 1, 'served')`); err != nil {
			t.Fatal(err)
		}
	}
	flush() // the first flush prunes
	addExpired()
	flush()
	if !tableRows(t, pool)["old.example/k"] {
		t.Fatal("an idle store pruned again at once")
	}
	store.Record(botauth.Bot{KeyID: "k", Agent: "agent.example"}, botauth.TreatmentServed)
	flush()
	if tableRows(t, pool)["old.example/k"] {
		t.Fatal("a flush that wrote did not prune")
	}
	addExpired()
	now = now.Add(time.Hour)
	flush()
	if tableRows(t, pool)["old.example/k"] {
		t.Fatal("an idle store did not prune after an hour")
	}
}

func TestSeenStorePruneRunsEveryDeleteWhenOneFails(t *testing.T) {
	pool := testdb.Open(t)
	exec := func(ctx context.Context, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(t.Context(), `INSERT INTO signed_bots VALUES ('old.example', 'k', now() - interval '40 days', now() - interval '40 days', 1, 'served')`)
	exec(t.Context(), `INSERT INTO signed_bot_flushes VALUES (gen_random_uuid(), now() - interval '2 days')`)
	exec(t.Context(), `CREATE FUNCTION test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	exec(t.Context(), `CREATE TRIGGER test_refuse BEFORE DELETE ON signed_bots FOR EACH ROW EXECUTE FUNCTION test_refuse()`)
	t.Cleanup(func() { exec(context.Background(), `DROP FUNCTION test_refuse() CASCADE`) })
	if err := botauth.NewSeenStore(pool).Flush(t.Context()); err == nil {
		t.Fatal("Flush hid the failed delete")
	}
	var receipts int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM signed_bot_flushes`).Scan(&receipts); err != nil {
		t.Fatal(err)
	}
	if receipts != 0 {
		t.Fatalf("%d old receipts left: the failed delete skipped the others", receipts)
	}
}

func TestSeenStoreStopWaitsForTheLastFlush(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	stop := store.Start(time.Hour, func(err error) { t.Errorf("flush: %v", err) })
	store.Record(botauth.Bot{KeyID: "k", Agent: "agent.example"}, botauth.TreatmentServed)
	// The shutdown deadline may already have passed when stop runs.
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if err := stop(expired); err != nil {
		t.Fatal(err)
	}
	if !tableRows(t, pool)["agent.example/k"] {
		t.Fatal("stop returned before the last counts were saved")
	}
}

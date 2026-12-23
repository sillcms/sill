package botauth_test

import (
	"testing"
	"time"

	"gocms/api/internal/botauth"
	"gocms/api/internal/testdb"
)

func TestSeenStoreRecordsCountsAndPrunes(t *testing.T) {
	pool := testdb.Open(t)
	store := botauth.NewSeenStore(pool)
	bot := botauth.Bot{KeyID: "kid-1", Agent: "agent.example"}

	store.Record(bot, botauth.TreatmentServed)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	list, err := store.List(t.Context(), 10)
	if err != nil || len(list) != 1 || list[0].KeyID != "kid-1" || list[0].Agent != "agent.example" || list[0].Count != 1 || list[0].LastTreatment != botauth.TreatmentServed {
		t.Fatalf("after first flush = %+v, %v", list, err)
	}

	store.Record(bot, botauth.TreatmentServed)
	store.Record(bot, botauth.TreatmentRateLimited)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	list, _ = store.List(t.Context(), 10)
	if len(list) != 1 || list[0].Count != 3 || list[0].LastTreatment != botauth.TreatmentRateLimited {
		t.Fatalf("after second flush = %+v", list)
	}

	for id, age := range map[string]time.Duration{"old": 31 * 24 * time.Hour, "recent": 29 * 24 * time.Hour} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO signed_bots (key_id, agent, first_seen, last_seen, hits, last_treatment)
			VALUES ($1, 'a.example', now() - $2::interval, now() - $2::interval, 1, 'served')`, id, age.String()); err != nil {
			t.Fatal(err)
		}
	}
	store.Record(bot, botauth.TreatmentServed)
	if err := store.Flush(t.Context()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// The table itself: List hides expired rows whether or not they were deleted.
	if got := tableRows(t, pool); len(got) != 2 || !got["a.example/recent"] || !got["agent.example/kid-1"] {
		t.Fatalf("after prune rows = %v, want the 31-day row gone and the others kept", got)
	}
}

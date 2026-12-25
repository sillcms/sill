package auth

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/testdb"
)

func TestLoginHistoryFilter(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	me, other := testdb.User(t, pool, "editor"), testdb.User(t, pool, "editor")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		user    uuid.UUID
		success bool
		method  string
		at      time.Time
	}{
		{me, true, "password", start},
		{me, false, "password", start.Add(24*time.Hour - time.Second)},
		{me, true, "oidc", start.Add(24 * time.Hour)},
		{me, false, "totp", start.Add(48 * time.Hour)},
		{other, false, "password", start},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO login_history (id, user_id, email, success, method, created_at)
			VALUES (gen_random_uuid(), $1, 'x@example.test', $2, $3, $4)`, row.user, row.success, row.method, row.at); err != nil {
			t.Fatal(err)
		}
	}
	yes, no, nextDay := true, false, start.Add(24*time.Hour)
	for _, tt := range []struct {
		name   string
		filter LoginHistoryFilter
		want   LoginHistoryTotals
	}{
		{"all of mine", LoginHistoryFilter{}, LoginHistoryTotals{4, 2, 2}},
		{"signed in", LoginHistoryFilter{Success: &yes}, LoginHistoryTotals{2, 2, 0}},
		{"failed passwords", LoginHistoryFilter{Success: &no, Method: "password"}, LoginHistoryTotals{1, 0, 1}},
		{"first day", LoginHistoryFilter{From: &start, To: &nextDay}, LoginHistoryTotals{2, 1, 1}},
		{"from the second day", LoginHistoryFilter{From: &nextDay}, LoginHistoryTotals{2, 1, 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			totals, err := store.CountLoginHistory(t.Context(), me, tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			if totals != tt.want {
				t.Errorf("totals = %+v, want %+v", totals, tt.want)
			}
			rows, err := store.ListLoginHistory(t.Context(), me, tt.filter, 1, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 {
				t.Errorf("a page of one has %d rows; the totals must not depend on the page", len(rows))
			}
		})
	}
}

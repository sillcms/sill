package audit_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/audit"
	"gocms/api/internal/testdb"
)

func input(user uuid.UUID, action, objectID string) audit.Input {
	return audit.Input{
		UserID: user, Via: audit.ViaAdmin, Action: action,
		ObjectKind: "entry", ObjectID: objectID, ObjectName: "Audit item", Changes: 1,
	}
}

func TestListFiltersAndPagesByCursor(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	me, other := testdb.User(t, pool, "administrator"), testdb.User(t, pool, "editor")
	entry, redirect := uuid.NewString(), uuid.NewString()
	base := time.Now().Add(-time.Hour)
	for i, in := range []audit.Input{
		input(me, "entries.create", entry),
		input(me, "entries.save", entry),
		input(other, "entries.publish", entry),
		input(me, "redirects.create", redirect),
	} {
		in.ObjectKind = "entry"
		if i == 3 {
			in.ObjectKind = "redirect"
		}
		if err := store.Record(t.Context(), in); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = $1, updated_at = $1 WHERE action = 'entries.create'`, base); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = $1, updated_at = $1 WHERE action = 'entries.save'`, base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = $1, updated_at = $1 WHERE action = 'entries.publish'`, base.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = $1, updated_at = $1 WHERE action = 'redirects.create'`, base.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name   string
		filter audit.Filter
		want   int
		first  string
	}{
		{"all", audit.Filter{}, 4, "redirects.create"},
		{"person", audit.Filter{UserID: &me}, 3, "redirects.create"},
		{"action", audit.Filter{Action: "entries.save"}, 1, "entries.save"},
		{"kind", audit.Filter{Kind: "entry"}, 3, "entries.publish"},
		{"item", audit.Filter{Item: redirect}, 1, "redirects.create"},
		{"part of an item's id", audit.Filter{Item: strings.ToUpper(redirect[:20])}, 1, "redirects.create"},
		{"part of an item's name", audit.Filter{Item: "dit ITEM"}, 4, "redirects.create"},
		{"no pattern characters", audit.Filter{Item: "Audit_item"}, 0, ""},
		{"dates", audit.Filter{From: &base, To: timePtr(base.Add(2 * time.Minute))}, 2, "entries.save"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows, next, err := store.List(t.Context(), tt.filter, nil, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != tt.want {
				t.Fatalf("rows = %d, want %d", len(rows), tt.want)
			}
			if len(rows) > 0 && rows[0].Action != tt.first {
				t.Errorf("first action = %q, want %q", rows[0].Action, tt.first)
			}
			if tt.want < 4 && next != nil {
				t.Errorf("filtered page has a next cursor")
			}
		})
	}

	var seen []uuid.UUID
	var cursor = (*audit.Cursor)(nil)
	for len(seen) < 4 {
		rows, next, err := store.List(t.Context(), audit.Filter{}, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			seen = append(seen, row.ID)
		}
		cursor = next
		if next == nil {
			break
		}
	}
	if len(seen) != 4 || len(map[uuid.UUID]bool{seen[0]: true, seen[1]: true, seen[2]: true, seen[3]: true}) != 4 {
		t.Fatalf("cursor pages saw %v, want four different rows", seen)
	}
}

func TestDraftSavesCoalesceOnceAcrossConcurrentWriters(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user := testdb.User(t, pool, "author")
	entry := uuid.NewString()
	in := input(user, "entries.save", entry)
	in.CoalesceDraft = true

	const writes = 12
	var wg sync.WaitGroup
	errs := make(chan error, writes)
	for range writes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- store.Record(t.Context(), in)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	rows, _, err := store.List(t.Context(), audit.Filter{Action: "entries.save"}, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("concurrent draft saves rows = %d, want 1", len(rows))
	}
	if rows[0].Changes != writes {
		t.Fatalf("coalesced changes = %d, want %d", rows[0].Changes, writes)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	rows, _, err = store.List(t.Context(), audit.Filter{Action: "entries.save"}, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows after the ten-minute window = %d, want 2", len(rows))
	}
}

// The server's own locks have one-number keys, which an object's id must not reach.
func TestADraftSaveWaitsForNoLockItsObjectCanName(t *testing.T) {
	pool := testdb.Open(t)
	in := input(testdb.User(t, pool, "editor"), "entries.save", "an id")
	in.CoalesceDraft = true
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, in.UserID.String()+"|entries.save|entry|an id"); err != nil {
		t.Fatal(err)
	}
	if err := audit.NewStore(pool).Record(t.Context(), in); err != nil {
		t.Fatalf("a save while another session holds the one-number hash of its object = %v, want no error", err)
	}
}

func TestDraftSavesByAnotherWayAreAnotherRow(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user, admin := testdb.User(t, pool, "author"), testdb.User(t, pool, "administrator")
	in := input(user, "entries.save", uuid.NewString())
	in.CoalesceDraft = true
	viewedAs, token, otherToken, mcp := in, in, in, in
	viewedAs.ImpersonatorID = &admin
	// Two tokens of one person may have the same name.
	one, two := uuid.New(), uuid.New()
	token.Via, token.TokenID, token.TokenName = audit.ViaAPIToken, &one, "automation"
	otherToken.Via, otherToken.TokenID, otherToken.TokenName = audit.ViaAPIToken, &two, "automation"
	mcp.Via, mcp.TokenID, mcp.TokenName = audit.ViaMCP, &one, "automation"
	ways := []audit.Input{viewedAs, in, token, otherToken, mcp}
	for range 2 {
		for _, way := range ways {
			if err := store.Record(t.Context(), way); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(ways) {
		t.Fatalf("rows = %d, want one for each of %d ways: %+v", len(rows), len(ways), rows)
	}
	for _, row := range rows {
		if row.Changes != 2 {
			t.Errorf("changes = %d, want 2: %+v", row.Changes, row)
		}
	}
	if first := rows[len(rows)-1]; first.Impersonator == nil || first.Impersonator.ID != admin {
		t.Errorf("first row = %+v, want the administrator behind it", first)
	}
	// What an administrator did while viewing as somebody is theirs too.
	rows, _, err = store.List(t.Context(), audit.Filter{UserID: &admin}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Impersonator == nil {
		t.Errorf("rows of the administrator = %+v, want the one made while viewing as the author", rows)
	}
}

func TestRecordKeepsTheRowOfAPersonBeingDeleted(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user, admin := testdb.User(t, pool, "author"), testdb.User(t, pool, "administrator")
	byAuthor := input(user, "entries.create", uuid.NewString())
	viewedAs := input(admin, "entries.create", uuid.NewString())
	other := testdb.User(t, pool, "administrator")
	viewedAs.ImpersonatorID = &other
	for gone, in := range map[uuid.UUID]audit.Input{user: byAuthor, other: viewedAs} {
		if err := testdb.ChangeDuring(t, pool, func() error { return store.Record(t.Context(), in) }, `DELETE FROM users WHERE id = $1`, gone); err != nil {
			t.Errorf("record during the delete = %v, want the row kept", err)
		}
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want both", rows)
	}
	for _, row := range rows {
		switch row.ObjectID {
		case byAuthor.ObjectID:
			if row.Actor != nil {
				t.Errorf("row of the deleted author = %+v, want no actor", row)
			}
		case viewedAs.ObjectID:
			if row.Actor == nil || row.Actor.ID != admin || row.Impersonator != nil {
				t.Errorf("row of the deleted administrator = %+v, want the actor kept and nobody behind them", row)
			}
		}
	}
}

func TestDeletedUserRowsStayWithoutAName(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user := testdb.User(t, pool, "editor")
	if err := store.Record(t.Context(), input(user, "entries.create", uuid.NewString())); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM users WHERE id = $1`, user); err != nil {
		t.Fatal(err)
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows after deleting the user = %d, want 1", len(rows))
	}
	if rows[0].Actor != nil {
		t.Fatalf("actor = %+v, want nil without a name", rows[0].Actor)
	}
}

func TestDeleteExpired(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user := testdb.User(t, pool, "administrator")
	for _, age := range []time.Duration{366 * 24 * time.Hour, 10 * 24 * time.Hour} {
		if err := store.Record(t.Context(), input(user, "entries.create", uuid.NewString())); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = now() - $1::interval, updated_at = created_at WHERE id = (SELECT id FROM audit_log ORDER BY created_at DESC LIMIT 1)`, age.String()); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := store.DeleteExpired(t.Context(), 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows left = %d, want 1", len(rows))
	}
}

func timePtr(v time.Time) *time.Time { return &v }

func TestCleanupWorkerDeletesExpiredRows(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user := testdb.User(t, pool, "administrator")
	for _, age := range []time.Duration{366 * 24 * time.Hour, 10 * 24 * time.Hour} {
		if err := store.Record(t.Context(), input(user, "entries.create", uuid.NewString())); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `UPDATE audit_log SET created_at = now() - $1::interval, updated_at = created_at WHERE id = (SELECT id FROM audit_log ORDER BY created_at DESC LIMIT 1)`, age.String()); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.NewCleanupWorker(store, 365*24*time.Hour).Work(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rows left = %d, want 1", count)
	}
}

func TestAnImpersonatedSaveStaysMarkedWhenTheAdministratorIsGone(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	user, admin := testdb.User(t, pool, "author"), testdb.User(t, pool, "administrator")
	own := input(user, "entries.save", uuid.NewString())
	own.CoalesceDraft = true
	viewedAs := own
	viewedAs.ImpersonatorID = &admin
	if err := store.Record(t.Context(), viewedAs); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM users WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(t.Context(), own); err != nil {
		t.Fatal(err)
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the author's own save apart from the administrator's", rows)
	}
	if rows[0].Impersonated || !rows[1].Impersonated {
		t.Errorf("impersonated = %v, %v; want only the older row", rows[0].Impersonated, rows[1].Impersonated)
	}
}

func TestALateSaveJoinsTheRowOfItsOwnDraft(t *testing.T) {
	pool := testdb.Open(t)
	store := audit.NewStore(pool)
	first, second := uuid.New(), uuid.New()
	save := input(testdb.User(t, pool, "author"), "entries.save", uuid.NewString())
	save.CoalesceDraft = true
	// The first draft's second save is recorded only after the entry was
	// published and its next draft saved.
	for _, s := range []struct {
		draft uuid.UUID
		title string
	}{{first, "First"}, {second, "Second"}, {first, "First again"}} {
		save.DraftID, save.ObjectName = &s.draft, s.title
		if err := store.Record(t.Context(), save); err != nil {
			t.Fatal(err)
		}
	}
	rows, _, err := store.List(t.Context(), audit.Filter{}, nil, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ObjectName != "Second" || rows[0].Changes != 1 || rows[1].ObjectName != "First again" || rows[1].Changes != 2 {
		t.Fatalf("rows = %+v, want Second once and First again twice", rows)
	}
}

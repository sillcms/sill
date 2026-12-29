package comments_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/comments"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func entry(t *testing.T, pool *pgxpool.Pool, lang, slug string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'post', $2, $3, $4, 'published', $2)`, id, slug, lang, uuid.New()); err != nil {
		t.Fatalf("insert entry: %v", err)
	}
	return id
}

type commentSpec struct {
	parent         *uuid.UUID
	state          string
	email          string
	stateChangedAt time.Time
}

func comment(t *testing.T, pool *pgxpool.Pool, entryID uuid.UUID, spec commentSpec) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if spec.state == "" {
		spec.state = comments.StatePending
	}
	var email any
	if spec.email != "" {
		email = comments.NormalizeEmail(spec.email)
	}
	stateChanged := spec.stateChangedAt
	if stateChanged.IsZero() {
		stateChanged = time.Now()
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, email, body, state, state_changed_at)
		VALUES ($1, $2, $3, 'A visitor', $4, 'Text', $5, $6)`, id, entryID, spec.parent, email, spec.state, stateChanged); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	return id
}

func store(pool *pgxpool.Pool) *comments.Store {
	return comments.NewStore(pool, deploy.NotifierFunc(deploy.RecordTagsTx))
}

func pendingTags(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT tag FROM pending_publish_tags ORDER BY tag`)
	if err != nil {
		t.Fatalf("read pending tags: %v", err)
	}
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect pending tags: %v", err)
	}
	return tags
}

func stateOf(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	var state string
	if err := pool.QueryRow(t.Context(), `SELECT state FROM comments WHERE id = $1`, id).Scan(&state); err != nil {
		t.Fatalf("read comment state: %v", err)
	}
	return state
}

func TestListApprovedForEntryShowsOnlyVisibleApprovedOldestFirst(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "public-comments")
	first := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
	pending := comment(t, pool, entryID, commentSpec{state: comments.StatePending})
	spam := comment(t, pool, entryID, commentSpec{state: comments.StateSpam})
	trash := comment(t, pool, entryID, commentSpec{state: comments.StateTrash})
	older := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
	reply := comment(t, pool, entryID, commentSpec{parent: &first, state: comments.StateApproved})
	hiddenReply := comment(t, pool, entryID, commentSpec{parent: &pending, state: comments.StateApproved})

	if _, err := pool.Exec(t.Context(), `UPDATE comments SET created_at = $2, name = 'First', body = 'first body' WHERE id = $1`, first, time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE comments SET created_at = $2, name = 'Older', body = 'older body' WHERE id = $1`, older, time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	list, more, err := store(pool).ListApprovedForEntry(t.Context(), entryID, []string{"post"})
	if err != nil {
		t.Fatalf("ListApprovedForEntry: %v", err)
	}
	if more {
		t.Fatal("more = true, want false")
	}
	got := make([]uuid.UUID, 0, len(list))
	for _, item := range list {
		got = append(got, item.ID)
	}
	want := []uuid.UUID{older, first, reply}
	if len(got) != len(want) {
		t.Fatalf("visible comments = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("visible comments = %v, want %v", got, want)
		}
	}
	for _, hidden := range []uuid.UUID{pending, spam, trash, hiddenReply} {
		for _, item := range list {
			if item.ID == hidden {
				t.Fatalf("hidden comment %s is visible in %+v", hidden, list)
			}
		}
	}
	if list[1].ParentID != nil {
		t.Fatalf("root parent = %v, want nil", list[1].ParentID)
	}
	if list[2].ParentID == nil || *list[2].ParentID != first {
		t.Fatalf("reply parent = %v, want %s", list[2].ParentID, first)
	}
}

func TestListApprovedForEntryStopsAtTwoHundred(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "many-comments")
	for i := range 201 {
		id := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
		if _, err := pool.Exec(t.Context(), `UPDATE comments SET created_at = $2 WHERE id = $1`, id, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}

	list, more, err := store(pool).ListApprovedForEntry(t.Context(), entryID, []string{"post"})
	if err != nil {
		t.Fatalf("ListApprovedForEntry: %v", err)
	}
	if len(list) != 200 || !more {
		t.Fatalf("len, more = %d, %v; want 200, true", len(list), more)
	}
	var lastCreated time.Time
	if err := pool.QueryRow(t.Context(), `SELECT created_at FROM comments WHERE id = $1`, list[len(list)-1].ID).Scan(&lastCreated); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(199 * time.Second); !lastCreated.Equal(want) {
		t.Fatalf("last returned created_at = %s, want the 200th at %s", lastCreated, want)
	}
}

// A reply saved in the same instant as its first comment can have the lower id.
func TestListApprovedForEntryNeverCutsAFirstCommentFromItsReply(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "same-instant")
	root, reply := uuid.MustParse("ffffffff-0000-4000-8000-000000000001"), uuid.MustParse("00000000-0000-4000-8000-000000000001")
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, body, state, created_at)
		SELECT gen_random_uuid(), $1, 'A visitor', 'Text', 'approved', '2026-01-01'::timestamptz + n * interval '1 second' FROM generate_series(1, 199) n`, entryID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, body, state, created_at)
		VALUES ($2, $1, NULL, 'A visitor', 'Text', 'approved', '2026-01-02'), ($3, $1, $2, 'A visitor', 'Text', 'approved', '2026-01-02')`, entryID, root, reply); err != nil {
		t.Fatal(err)
	}
	list, more, err := store(pool).ListApprovedForEntry(t.Context(), entryID, []string{"post"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 200 || !more {
		t.Fatalf("len, more = %d, %v; want 200, true", len(list), more)
	}
	if list[199].ID != root {
		t.Fatalf("last = %s, want the first comment %s", list[199].ID, root)
	}
}

func TestListApprovedForEntryStopsAtTheTimeLimit(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "slow-comments")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), `LOCK TABLE comments IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*comments.ListTimeout)
	defer cancel()
	if _, _, err := store(pool).ListApprovedForEntry(ctx, entryID, []string{"post"}); !errors.Is(err, db.ErrTimeout) {
		t.Fatalf("ListApprovedForEntry error = %v, want db.ErrTimeout", err)
	}
}

func TestListApprovedForEntryIsNotFoundForAnUnpublishedEntry(t *testing.T) {
	pool := testdb.Open(t)
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
		VALUES ($1, 'post', 'draft-comments', 'en', $2, 'draft', 'draft-comments')`, id, uuid.New()); err != nil {
		t.Fatal(err)
	}
	_, _, err := store(pool).ListApprovedForEntry(t.Context(), id, []string{"post"})
	if !errors.Is(err, comments.ErrNotFound) {
		t.Fatalf("ListApprovedForEntry error = %v, want ErrNotFound", err)
	}
}

func TestListApprovedForEntryIsNotFoundWhenTheLanguageIsInactive(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "inactive-language-comments")
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET status = 'published' WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool) })
	if _, err := pool.Exec(t.Context(), `UPDATE languages SET active = false WHERE code = 'en'`); err != nil {
		t.Fatal(err)
	}
	_, _, err := store(pool).ListApprovedForEntry(t.Context(), entryID, []string{"post"})
	if !errors.Is(err, comments.ErrNotFound) {
		t.Fatalf("ListApprovedForEntry error = %v, want ErrNotFound", err)
	}
}

func TestBulkModerateWithOneOldVersionChangesNothing(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "bulk-post")
	first := comment(t, pool, entryID, commentSpec{})
	second := comment(t, pool, entryID, commentSpec{})

	_, err := store(pool).BulkModerate(t.Context(), []comments.VersionedItem{{ID: first, Version: 1}, {ID: second, Version: 99}}, comments.StateApproved)
	if !errors.Is(err, comments.ErrStale) {
		t.Fatalf("BulkModerate error = %v, want ErrStale", err)
	}
	if got := stateOf(t, pool, first); got != comments.StatePending {
		t.Fatalf("first state = %q, want pending", got)
	}
	if got := stateOf(t, pool, second); got != comments.StatePending {
		t.Fatalf("second state = %q, want pending", got)
	}
	if tags := pendingTags(t, pool); len(tags) != 0 {
		t.Fatalf("pending tags after rollback = %v, want none", tags)
	}
}

func TestVisibilityChangingModerationQueuesOnlyTheEntryCommentTag(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "moderated-post")
	id := comment(t, pool, entryID, commentSpec{})

	if _, err := store(pool).Moderate(t.Context(), id, comments.StateApproved, 1); err != nil {
		t.Fatalf("approve: %v", err)
	}
	want := "comments:" + entryID.String()
	if tags := pendingTags(t, pool); len(tags) != 1 || tags[0] != want {
		t.Fatalf("pending tags after approving = %v, want [%s]", tags, want)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM pending_publish_tags`); err != nil {
		t.Fatal(err)
	}

	pending := comment(t, pool, entryID, commentSpec{})
	if _, err := store(pool).Moderate(t.Context(), pending, comments.StateSpam, 1); err != nil {
		t.Fatalf("spam: %v", err)
	}
	if tags := pendingTags(t, pool); len(tags) != 0 {
		t.Fatalf("pending tags after pending to spam = %v, want none", tags)
	}
}

func TestApprovingAReplyUnderAnApprovedCommentQueuesTheEntryTag(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "reply-post")
	root := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
	reply := comment(t, pool, entryID, commentSpec{parent: &root})

	if _, err := store(pool).Moderate(t.Context(), reply, comments.StateApproved, 1); err != nil {
		t.Fatalf("approve reply: %v", err)
	}
	want := "comments:" + entryID.String()
	if tags := pendingTags(t, pool); len(tags) != 1 || tags[0] != want {
		t.Fatalf("pending tags after approving reply = %v, want [%s]", tags, want)
	}
}

func TestPurgeExpiredDeletesTrashAfterThirtyDaysOnly(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "purge-post")
	old := comment(t, pool, entryID, commentSpec{state: comments.StateTrash, stateChangedAt: time.Now().Add(-31 * 24 * time.Hour)})
	oldSpam := comment(t, pool, entryID, commentSpec{state: comments.StateSpam, stateChangedAt: time.Now().Add(-31 * 24 * time.Hour)})
	recent := comment(t, pool, entryID, commentSpec{state: comments.StateTrash, stateChangedAt: time.Now().Add(-29 * 24 * time.Hour)})

	if err := comments.PurgeExpired(t.Context(), pool); err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	var oldExists, oldSpamExists, recentExists bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM comments WHERE id = $1), EXISTS (SELECT 1 FROM comments WHERE id = $2), EXISTS (SELECT 1 FROM comments WHERE id = $3)`, old, oldSpam, recent).Scan(&oldExists, &oldSpamExists, &recentExists); err != nil {
		t.Fatal(err)
	}
	if oldExists {
		t.Fatal("31-day trash comment stayed")
	}
	if oldSpamExists {
		t.Fatal("31-day spam comment stayed")
	}
	if !recentExists {
		t.Fatal("29-day trash comment was purged")
	}
}

// A moderator's change locks its comments in id order. The purge must do the
// same, or the two end in a deadlock.
func TestPurgeExpiredLocksInIDOrder(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "purge-order")
	low, high := uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("ffffffff-0000-4000-8000-000000000001")
	// The high id is written first and is older, so a scan of the table and one
	// of the date index both reach it first.
	for i, id := range []uuid.UUID{high, low} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, body, state, state_changed_at)
			VALUES ($1, $2, 'A visitor', 'Text', 'spam', now() - make_interval(days => $3))`, id, entryID, 40-i); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	lock := func(id uuid.UUID) error {
		_, err := tx.Exec(t.Context(), `SELECT 1 FROM comments WHERE id = $1 FOR UPDATE`, id)
		return err
	}
	if err := lock(low); err != nil {
		t.Fatal(err)
	}
	purged := make(chan error, 1)
	go func() { purged <- comments.PurgeExpired(t.Context(), pool) }()
	waitForLocks(t, pool, 1)
	if err := lock(high); err != nil {
		t.Errorf("lock the second comment while the purge waits for the first: %v", err)
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Errorf("PurgeExpired: %v", err)
	}
}

// The purge and a moderator's change must take turns before either locks
// comment rows; their row scan orders need not be the same.
func TestPurgeExpiredWaitsForModeration(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "purge-moderation-lock")
	old := comment(t, pool, entryID, commentSpec{state: comments.StateSpam, stateChangedAt: time.Now().Add(-31 * 24 * time.Hour)})

	holder, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := holder.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtext('comment_moderation'))`); err != nil {
		t.Fatal(err)
	}
	purged := make(chan error, 1)
	go func() { purged <- comments.PurgeExpired(t.Context(), pool) }()

	waiting := false
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-purged:
			t.Fatalf("PurgeExpired finished while moderation held its lock: %v", err)
		default:
		}
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'active'
			AND wait_event_type = 'Lock' AND wait_event = 'advisory'
			AND query LIKE '%pg_advisory_xact_lock%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PurgeExpired never waited for the moderation lock")
		}
	}
	if err := holder.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-purged; err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM comments WHERE id = $1)`, old).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("the expired spam comment stayed after moderation released the lock")
	}
}

func TestStoredEmailIsAlwaysNormalized(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "stored-email")
	for _, email := range []string{"Person@example.com", " person@example.com", "person@example.com\t"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, name, email, body)
			VALUES ($1, $2, 'A visitor', $3, 'Text')`, uuid.New(), entryID, email); err == nil {
			t.Errorf("%q was stored; deleting by address would miss it", email)
		}
	}
}

// The replies of a comment a moderator removed were hidden with it, so nothing
// that deletes the comment for good may bring them to the page.
func TestPurgeExpiredDeletesTheHiddenRepliesOfAnOldSpamComment(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "purge-replies")
	spam := comment(t, pool, entryID, commentSpec{state: comments.StateSpam, stateChangedAt: time.Now().Add(-31 * 24 * time.Hour)})
	comment(t, pool, entryID, commentSpec{parent: &spam, state: comments.StateApproved})
	keep := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})

	if err := comments.PurgeExpired(t.Context(), pool); err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	rows, err := pool.Query(t.Context(), `SELECT id FROM comments`)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0] != keep {
		t.Errorf("comments left = %v, want only the approved first comment %s", left, keep)
	}
	if tags := pendingTags(t, pool); len(tags) != 0 {
		t.Errorf("tags = %v, want none: nothing visible changed", tags)
	}
}

func TestDeleteByEmailSendsHiddenRepliesBackToAModerator(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "delete-hidden")
	spam := comment(t, pool, entryID, commentSpec{state: comments.StateSpam, email: "person@example.com"})
	reply := comment(t, pool, entryID, commentSpec{parent: &spam, state: comments.StateApproved, email: "other@example.com"})

	if _, err := store(pool).DeleteByEmail(t.Context(), "person@example.com"); err != nil {
		t.Fatalf("DeleteByEmail: %v", err)
	}
	if got := stateOf(t, pool, reply); got != comments.StatePending {
		t.Errorf("reply state = %q, want pending", got)
	}
	if tags := pendingTags(t, pool); len(tags) != 0 {
		t.Errorf("tags = %v, want none: nothing visible changed", tags)
	}
}

func TestDeleteByEmailHidesAReplyThatArrivesMeanwhile(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "delete-late-reply")
	root := comment(t, pool, entryID, commentSpec{state: comments.StateSpam, email: "person@example.com"})
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()
	reply, own := uuid.New(), uuid.New()
	for id, email := range map[uuid.UUID]string{reply: "other@example.com", own: "person@example.com"} {
		if _, err := tx.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, email, body, state)
			VALUES ($1, $2, $3, 'A visitor', $4, 'Text', 'approved')`, id, entryID, root, email); err != nil {
			t.Fatal(err)
		}
	}
	deleted := make(chan error, 1)
	go func() {
		_, err := store(pool).DeleteByEmail(t.Context(), "person@example.com")
		deleted <- err
	}()
	waitForLocks(t, pool, 1)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("DeleteByEmail: %v", err)
	}
	got, err := store(pool).Get(t.Context(), reply)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != comments.StatePending {
		t.Errorf("reply state = %q, want pending: it was hidden under a spam comment", got.State)
	}
	if _, err := store(pool).Get(t.Context(), own); !errors.Is(err, comments.ErrNotFound) {
		t.Errorf("the person's own late reply: err = %v, want ErrNotFound", err)
	}
}

// The deletion finds a late reply only after it holds the first comment, while a
// moderator's change of that reply asks for the two the other way round.
func TestDeleteByEmailAndModerationDoNotDeadlock(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "delete-and-moderate")
	root, reply := uuid.MustParse("ffffffff-0000-4000-8000-000000000001"), uuid.MustParse("00000000-0000-4000-8000-000000000001")
	insert := func(tx pgx.Tx, id uuid.UUID, parent *uuid.UUID, email string) {
		t.Helper()
		if _, err := tx.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, email, body)
			VALUES ($1, $2, $3, 'A visitor', $4, 'Text')`, id, entryID, parent, email); err != nil {
			t.Fatal(err)
		}
	}
	begin := func() pgx.Tx {
		t.Helper()
		tx, err := pool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}
	commit := func(tx pgx.Tx) {
		t.Helper()
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	first := begin()
	insert(first, root, nil, "person@example.com")
	commit(first)

	visitor, holder := begin(), begin()
	insert(visitor, reply, &root, "other@example.com")
	if _, err := holder.Exec(t.Context(), `SELECT 1 FROM comments WHERE id = $1 FOR KEY SHARE`, root); err != nil {
		t.Fatal(err)
	}
	s := store(pool)
	deleted, moderated := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := s.DeleteByEmail(t.Context(), "person@example.com")
		deleted <- err
	}()
	waitForLocks(t, pool, 1)
	commit(visitor)
	go func() {
		_, err := s.Moderate(t.Context(), reply, comments.StateApproved, 1)
		moderated <- err
	}()
	waitForLocks(t, pool, 2)
	commit(holder)
	if err := <-deleted; err != nil {
		t.Errorf("DeleteByEmail: %v", err)
	}
	if err := <-moderated; !errors.Is(err, comments.ErrStale) {
		t.Errorf("Moderate: err = %v, want ErrStale: the reply lost its first comment", err)
	}
}

// waitForLocks returns once n sessions of this database wait for another one.
func waitForLocks(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions wait for a lock, want %d", waiting, n)
		}
	}
}

func TestDeleteByEmailMakesEarlierReadsOfAReplyStale(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "delete-stale")
	root := comment(t, pool, entryID, commentSpec{state: comments.StateApproved, email: "person@example.com"})
	reply := comment(t, pool, entryID, commentSpec{parent: &root, state: comments.StatePending})

	s := store(pool)
	read, err := s.Get(t.Context(), reply)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteByEmail(t.Context(), "person@example.com"); err != nil {
		t.Fatalf("DeleteByEmail: %v", err)
	}
	if _, err := s.Moderate(t.Context(), reply, comments.StateApproved, read.Version); !errors.Is(err, comments.ErrStale) {
		t.Errorf("approving a reply read before its first comment was deleted: err = %v, want ErrStale", err)
	}
}

func TestDeleteByEmailRemovesEveryStateAndLanguageAndPromotesReplies(t *testing.T) {
	pool := testdb.Open(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('fr', 'fr') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	en := entry(t, pool, "en", "delete-en")
	fr := entry(t, pool, "fr", "delete-fr")
	address := " Person@Example.COM "
	root := comment(t, pool, en, commentSpec{state: comments.StateApproved, email: address})
	reply := comment(t, pool, en, commentSpec{parent: &root, state: comments.StateApproved, email: "other@example.com"})
	spam := comment(t, pool, en, commentSpec{state: comments.StateSpam, email: "person@example.com"})
	french := comment(t, pool, fr, commentSpec{state: comments.StateTrash, email: "person@example.com"})
	keep := comment(t, pool, fr, commentSpec{state: comments.StatePending, email: "keep@example.com"})

	deleted, err := store(pool).DeleteByEmail(t.Context(), "person@example.com")
	if err != nil {
		t.Fatalf("DeleteByEmail: %v", err)
	}
	if deleted != 3 {
		t.Fatalf("deleted = %d, want 3", deleted)
	}
	for _, id := range []uuid.UUID{root, spam, french} {
		var exists bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM comments WHERE id = $1)`, id).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Fatalf("comment %s stayed", id)
		}
	}
	var replyParent *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT parent_id FROM comments WHERE id = $1`, reply).Scan(&replyParent); err != nil {
		t.Fatal(err)
	}
	if replyParent != nil {
		t.Fatalf("reply parent = %v, want nil after its first comment was deleted", replyParent)
	}
	if got := stateOf(t, pool, reply); got != comments.StateApproved {
		t.Fatalf("visible reply state = %q, want approved", got)
	}
	if got := stateOf(t, pool, keep); got != comments.StatePending {
		t.Fatalf("unrelated comment state = %q, want pending", got)
	}
}

func TestCommentThreadRulesAreEnforced(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "thread-post")
	otherEntry := entry(t, pool, "en", "other-post")
	root := comment(t, pool, entryID, commentSpec{})
	reply := comment(t, pool, entryID, commentSpec{parent: &root})

	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, body)
		VALUES ($1, $2, $3, 'A visitor', 'Text')`, uuid.New(), entryID, reply); err == nil || !strings.Contains(err.Error(), "comments thread one level deep") {
		t.Fatalf("reply to a reply error = %v, want the one-level check", err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, body)
		VALUES ($1, $2, $3, 'A visitor', 'Text')`, uuid.New(), otherEntry, root); err == nil {
		t.Fatal("a reply across entries was stored")
	}
	other := comment(t, pool, entryID, commentSpec{})
	if _, err := pool.Exec(t.Context(), `UPDATE comments SET parent_id = $2 WHERE id = $1`, root, other); err == nil || !strings.Contains(err.Error(), "comments thread one level deep") {
		t.Fatalf("a comment with a reply became a reply itself: error = %v, want the one-level check", err)
	}
	// The foreign key is checked at the end of the statement, so the reply can
	// be written before the comment it answers.
	first, second := uuid.New(), uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO comments (id, entry_id, parent_id, name, body)
		VALUES ($1, $2, $3, 'A visitor', 'Text'), ($3, $2, $4, 'A visitor', 'Text')`, second, entryID, first, root); err == nil || !strings.Contains(err.Error(), "comments thread one level deep") {
		t.Fatalf("a reply to a reply in one statement: error = %v, want the one-level check", err)
	}
}

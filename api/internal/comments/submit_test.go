package comments_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/comments"
	"gocms/api/internal/db"
	"gocms/api/internal/testdb"
)

func openComments(t *testing.T, pool *pgxpool.Pool, types []string, blocked ...string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"enabled": true, "types": types, "blocked_words": blocked})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO site_settings (id, comments) VALUES (true, $1)
		ON CONFLICT (id) DO UPDATE SET comments = EXCLUDED.comments`, string(raw)); err != nil {
		t.Fatalf("open comments: %v", err)
	}
}

func tokenFor(entryID uuid.UUID, parentID *uuid.UUID, created time.Time) comments.FormToken {
	return comments.FormToken{EntryID: entryID, ParentID: parentID, CreatedAt: created}
}

func submission(entryID uuid.UUID, created time.Time) comments.SubmissionInput {
	return comments.SubmissionInput{
		Token: tokenFor(entryID, nil, created),
		Name:  "A visitor",
		Email: "Person@Example.com",
		Body:  "A comment worth reading",
		Now:   created.Add(4 * time.Second),
	}
}

func storedComment(t *testing.T, pool *pgxpool.Pool, entryID uuid.UUID) (name, email, body, state string, count int) {
	t.Helper()
	row := pool.QueryRow(t.Context(), `SELECT COALESCE(string_agg(name, '|'), ''), COALESCE(string_agg(email, '|'), ''),
		COALESCE(string_agg(body, '|'), ''), COALESCE(string_agg(state, '|'), ''), count(*) FROM comments WHERE entry_id = $1`, entryID)
	if err := row.Scan(&name, &email, &body, &state, &count); err != nil {
		t.Fatalf("read stored comments: %v", err)
	}
	return name, email, body, state, count
}

func TestFormTokenRoundTripRefusesChangedAndOld(t *testing.T) {
	signer := comments.NewTokenSigner("test secret")
	now := time.Now()
	signer.Now = func() time.Time { return now }
	entryID, parentID := uuid.New(), uuid.New()
	token := signer.Sign(entryID, &parentID)
	got, err := signer.Parse(token)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.EntryID != entryID || got.ParentID == nil || *got.ParentID != parentID || !got.CreatedAt.Equal(now) {
		t.Fatalf("token = %+v, want entry %s parent %s at %s", got, entryID, parentID, now)
	}
	encoded, sig, _ := strings.Cut(token, ".")
	first := "A"
	if sig[0] == 'A' {
		first = "B"
	}
	if _, err := signer.Parse(encoded + "." + first + sig[1:]); !errors.Is(err, comments.ErrBadToken) {
		t.Fatalf("changed token error = %v, want ErrBadToken", err)
	}
	signer.Now = func() time.Time { return now.Add(comments.FormTokenLifetime + time.Second) }
	if _, err := signer.Parse(token); !errors.Is(err, comments.ErrBadToken) {
		t.Fatalf("old token error = %v, want ErrBadToken", err)
	}
}

func TestRenewedFormTokenCanBeSentAtOnce(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-renewed")
	openComments(t, pool, []string{"post"})
	now := time.Now()
	signer := comments.NewTokenSigner("test secret")
	signer.Now = func() time.Time { return now.Add(-comments.FormTokenLifetime - time.Hour) }
	token := signer.Sign(entryID, nil)
	signer.Now = func() time.Time { return now }
	old, err := signer.Parse(token)
	if !errors.Is(err, comments.ErrOldToken) {
		t.Fatalf("old token error = %v, want ErrOldToken", err)
	}
	renewed, err := signer.Parse(signer.Renew(old))
	if err != nil {
		t.Fatalf("renewed token: %v", err)
	}
	in := submission(entryID, now)
	in.Token, in.Now = renewed, now
	got, err := store(pool).Submit(t.Context(), in)
	if err != nil || got.State != comments.StatePending {
		t.Fatalf("renewed form sent at once = %+v, %v; want pending", got, err)
	}
}

func TestSubmitRefusesInvisibleTextAndCountsALineBreakOnce(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-invisible")
	openComments(t, pool, []string{"post"})
	for _, hidden := range []string{"\u200e", "\u200f", "\u061c", "\u200b", "\u200d", "\u2060\ufeff", "\u3164", "\u2800"} {
		in := submission(entryID, time.Now().Add(-time.Minute))
		in.Name = hidden
		var validation comments.ValidationError
		if _, err := store(pool).Submit(t.Context(), in); !errors.As(err, &validation) || validation.Field != "name" {
			t.Fatalf("name %q error = %v, want a validation error of name", hidden, err)
		}
	}
	in := submission(entryID, time.Now().Add(-time.Minute))
	in.Name = "👩\u200d💻"
	in.Body = strings.Repeat("a\r\n", 2499) + "ab"
	if _, err := store(pool).Submit(t.Context(), in); err != nil {
		t.Fatalf("5,000 typed characters with line breaks: %v", err)
	}
	name, _, body, _, count := storedComment(t, pool, entryID)
	if count != 1 || name != in.Name || body != strings.Repeat("a\n", 2499)+"ab" {
		t.Fatalf("stored %d comments, name %q, body of %d bytes; want the emoji and plain line breaks", count, name, len(body))
	}
}

func TestSubmitStoresPendingNormalizedAndPublishesNothing(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-pending")
	openComments(t, pool, []string{"post"})
	created := time.Now().Add(-time.Minute)
	in := submission(entryID, created)
	in.Email = " Person@Example.COM\u00a0"

	got, err := store(pool).Submit(t.Context(), in)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if got.State != comments.StatePending || got.Duplicate {
		t.Fatalf("result = %+v, want one pending comment", got)
	}
	_, email, _, state, count := storedComment(t, pool, entryID)
	if count != 1 || email != "person@example.com" || state != comments.StatePending {
		t.Fatalf("stored count/email/state = %d %q %q, want one normalized pending", count, email, state)
	}
	if tags := pendingTags(t, pool); len(tags) != 0 {
		t.Fatalf("pending publish tags = %v, want none", tags)
	}
}

func TestSubmitEmailValidation(t *testing.T) {
	pool := testdb.Open(t)
	openComments(t, pool, []string{"post"})
	for name, email := range map[string]string{
		"empty":        "",
		"space inside": "person @example.com",
	} {
		entryID := entry(t, pool, "en", "submit-email-"+strings.ReplaceAll(name, " ", "-"))
		in := submission(entryID, time.Now().Add(-time.Minute))
		in.Email = email
		if _, err := store(pool).Submit(t.Context(), in); err == nil {
			t.Fatalf("%s email was stored", name)
		} else {
			var validation comments.ValidationError
			if !errors.As(err, &validation) || validation.Field != "email" {
				t.Fatalf("%s email error = %v, want a validation error of email", name, err)
			}
		}
		_, _, _, _, count := storedComment(t, pool, entryID)
		if count != 0 {
			t.Fatalf("%s email stored %d comments", name, count)
		}
	}
}

func TestSubmitStripsDirectionAndControlCharactersBeforeLength(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-controls")
	openComments(t, pool, []string{"post"})
	in := submission(entryID, time.Now().Add(-time.Minute))
	in.Name = "\u202a" + strings.Repeat("n", 80) + "\u2069\x00"
	in.Body = "first\u202eclean\x07\nline"
	if _, err := store(pool).Submit(t.Context(), in); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	name, _, body, _, _ := storedComment(t, pool, entryID)
	if name != strings.Repeat("n", 80) {
		t.Fatalf("stored name = %q, want 80 visible characters without controls", name)
	}
	if body != "firstclean\nline" {
		t.Fatalf("stored body = %q, want controls stripped and the line break kept", body)
	}
}

func TestSubmitMarksEverySpamRuleSpam(t *testing.T) {
	pool := testdb.Open(t)
	openComments(t, pool, []string{"post"}, "scam")
	tests := []struct {
		name  string
		alter func(*comments.SubmissionInput)
	}{
		{"filled trap", func(in *comments.SubmissionInput) { in.Website = "https://spam.example" }},
		{"under three seconds", func(in *comments.SubmissionInput) { in.Now = in.Token.CreatedAt.Add(2 * time.Second) }},
		{"more than two links", func(in *comments.SubmissionInput) {
			in.Body = "one https://a.example two https://b.example three www.c.example"
		}},
		{"blocked word", func(in *comments.SubmissionInput) { in.Body = "This has SCAM in mixed case" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entryID := entry(t, pool, "en", "spam-"+strings.ReplaceAll(tc.name, " ", "-"))
			in := submission(entryID, time.Now().Add(-time.Minute))
			tc.alter(&in)
			got, err := store(pool).Submit(t.Context(), in)
			if err != nil {
				t.Fatalf("Submit: %v", err)
			}
			if got.State != comments.StateSpam {
				t.Fatalf("state = %q, want spam", got.State)
			}
			_, _, _, state, count := storedComment(t, pool, entryID)
			if count != 1 || state != comments.StateSpam {
				t.Fatalf("stored count/state = %d %q, want one spam", count, state)
			}
		})
	}
}

func TestSubmitAllowsTwoLinks(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-two-links")
	openComments(t, pool, []string{"post"})
	in := submission(entryID, time.Now().Add(-time.Minute))
	in.Body = "See https://www.a.example and http://www.b.example"
	got, err := store(pool).Submit(t.Context(), in)
	if err != nil || got.State != comments.StatePending {
		t.Fatalf("two links = %+v, %v; want pending", got, err)
	}
}

func TestSubmitUnderThreeSecondsWithFractionalSignTimeIsSpam(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-fractional-age")
	openComments(t, pool, []string{"post"})
	rendered := time.Date(2026, 2, 1, 12, 0, 0, 900_000_000, time.UTC)
	sent := rendered.Add(2500 * time.Millisecond)
	signer := comments.NewTokenSigner("fractional age test secret")
	signer.Now = func() time.Time { return rendered }
	token := signer.Sign(entryID, nil)
	signer.Now = func() time.Time { return sent }
	verified, err := signer.Parse(token)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	in := submission(entryID, rendered)
	in.Token = verified
	in.Now = sent
	got, err := store(pool).Submit(t.Context(), in)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if got.State != comments.StateSpam {
		t.Fatalf("state = %q after 2.5 real seconds, want spam", got.State)
	}
}

func TestClosedEntryAnswersNotOpenBeforeInputValidation(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-closed-invalid")
	openComments(t, pool, []string{"post"})
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	in := submission(entryID, time.Now().Add(-time.Minute))
	in.Email = "not an address"
	_, err := store(pool).Submit(t.Context(), in)
	if !errors.Is(err, comments.ErrNotOpen) {
		t.Fatalf("Submit error = %v, want ErrNotOpen before input validation", err)
	}
}

func TestTwoIdenticalPostsAtOnceStoreOneComment(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-duplicate-race")
	openComments(t, pool, []string{"post"})
	in := submission(entryID, time.Now().Add(-time.Minute))
	results := make([]comments.SubmissionResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = store(pool).Submit(t.Context(), in)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
	}
	if results[0].Duplicate == results[1].Duplicate {
		t.Fatalf("duplicate results = %+v, want exactly one duplicate", results)
	}
	_, _, _, _, count := storedComment(t, pool, entryID)
	if count != 1 {
		t.Fatalf("stored comments = %d, want 1", count)
	}
}

// A visitor's text must not choose what the server waits for.
func TestSubmitWaitsForNoLockTheTextCanName(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-text-lock")
	openComments(t, pool, []string{"post"})
	in := submission(entryID, time.Now().Add(-time.Minute))
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	key := entryID.String() + "\x1f" + comments.NormalizeEmail(in.Email) + "\x1f" + in.Body
	if _, err := tx.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := store(pool).Submit(ctx, in); err != nil {
		t.Fatalf("Submit while another session holds the hash of its text: %v", err)
	}
}

func TestSubmitDoesNotQueueBehindABusyEntry(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-busy-entry")
	openComments(t, pool, []string{"post"})
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entryID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	in := submission(entryID, time.Now().Add(-time.Minute))
	if _, err := store(pool).Submit(ctx, in); !errors.Is(err, db.ErrConflict) {
		t.Fatalf("Submit on a locked entry = %v, want a conflict before the pool's ten seconds", err)
	}
	in.Name = ""
	var validation comments.ValidationError
	if _, err := store(pool).Submit(ctx, in); !errors.As(err, &validation) || validation.Field != "name" {
		t.Fatalf("empty name on a locked entry = %v, want the name refused without waiting", err)
	}
}

func TestSubmitAllowsOnlyFourWaitingPerProcess(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-waiting-cap")
	openComments(t, pool, []string{"post"})
	holder, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := holder.Exec(t.Context(), `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entryID); err != nil {
		t.Fatal(err)
	}

	outcomes := make(chan error, 5)
	for i := range 5 {
		in := submission(entryID, time.Now().Add(-time.Minute))
		in.Email = fmt.Sprintf("person%d@example.com", i)
		in.Body = fmt.Sprintf("A comment worth reading %d", i)
		go func() {
			_, err := store(pool).Submit(t.Context(), in)
			outcomes <- err
		}()
	}
	for deadline := time.Now().Add(1500 * time.Millisecond); ; time.Sleep(10 * time.Millisecond) {
		var waiting int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE '%FOR NO KEY UPDATE OF e%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d submissions wait for the entry, want 4", waiting)
		}
	}
	select {
	case err := <-outcomes:
		if !errors.Is(err, db.ErrConflict) {
			t.Fatalf("fifth Submit while four wait = %v, want busy", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("no submission answered busy while four comments wait for the entry")
	}
	if err := holder.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}

	for range 4 {
		if err := <-outcomes; err != nil {
			t.Fatalf("Submit after the entry unlocks: %v", err)
		}
	}
}

func TestSubmitRefusesEntriesWhoseFormIsGone(t *testing.T) {
	pool := testdb.Open(t)
	open := entry(t, pool, "en", "submit-open")
	openComments(t, pool, []string{"post"})
	cases := []struct {
		name  string
		setup func() uuid.UUID
	}{
		{"closed entry", func() uuid.UUID {
			id := entry(t, pool, "en", "submit-closed")
			if _, err := pool.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
			return id
		}},
		{"unpublished entry", func() uuid.UUID {
			id := uuid.New()
			if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
				VALUES ($1, 'post', 'submit-draft', 'en', $2, 'draft', 'submit-draft')`, id, uuid.New()); err != nil {
				t.Fatal(err)
			}
			return id
		}},
		{"type not enabled", func() uuid.UUID {
			id := uuid.New()
			if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, type, slug, lang, translation_group, status, title)
				VALUES ($1, 'page', 'submit-page', 'en', $2, 'published', 'submit-page')`, id, uuid.New()); err != nil {
				t.Fatal(err)
			}
			return id
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.setup()
			_, err := store(pool).Submit(t.Context(), submission(id, time.Now().Add(-time.Minute)))
			if !errors.Is(err, comments.ErrNotOpen) {
				t.Fatalf("Submit error = %v, want ErrNotOpen", err)
			}
			_, _, _, _, count := storedComment(t, pool, id)
			if count != 0 {
				t.Fatalf("stored %d comments, want none", count)
			}
		})
	}
	if _, err := pool.Exec(t.Context(), `UPDATE site_settings SET comments = '{"enabled": false, "types": [], "blocked_words": []}'`); err != nil {
		t.Fatal(err)
	}
	_, err := store(pool).Submit(t.Context(), submission(open, time.Now().Add(-time.Minute)))
	if !errors.Is(err, comments.ErrNotOpen) {
		t.Fatalf("switched-off Submit error = %v, want ErrNotOpen", err)
	}
}

func TestSubmitReplyNeedsAnApprovedFirstComment(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-replies")
	openComments(t, pool, []string{"post"})
	approved := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
	pending := comment(t, pool, entryID, commentSpec{state: comments.StatePending})
	created := time.Now().Add(-time.Minute)
	in := submission(entryID, created)
	in.Token.ParentID = &approved
	if _, err := store(pool).Submit(t.Context(), in); err != nil {
		t.Fatalf("reply Submit: %v", err)
	}
	var parent *uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT parent_id FROM comments WHERE body = $1`, in.Body).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent == nil || *parent != approved {
		t.Fatalf("stored parent = %v, want %s", parent, approved)
	}
	blocked := submission(entryID, created)
	blocked.Email = "other@example.com"
	blocked.Token.ParentID = &pending
	if _, err := store(pool).Submit(t.Context(), blocked); !errors.Is(err, comments.ErrNotOpen) {
		t.Fatalf("reply to pending error = %v, want ErrNotOpen", err)
	}
	var replies int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM comments WHERE parent_id = $1`, pending).Scan(&replies); err != nil {
		t.Fatal(err)
	}
	if replies != 0 {
		t.Fatalf("pending comment has %d replies, want none", replies)
	}
}

func TestEntryCloseCommittedWhileSubmitWaitsIsNotStored(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "submit-close-race")
	openComments(t, pool, []string{"post"})
	closer, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closer.Rollback(t.Context()) }()
	if _, err := closer.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		_, err := store(pool).Submit(t.Context(), submission(entryID, time.Now().Add(-time.Minute)))
		done <- outcome{err: err}
	}()
	select {
	case <-done:
		t.Fatal("Submit finished before the close committed; it did not wait for the locked entry")
	case <-time.After(100 * time.Millisecond):
	}
	if err := closer.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if !errors.Is(result.err, comments.ErrNotOpen) {
		t.Fatalf("Submit error after close = %v, want ErrNotOpen", result.err)
	}
	_, _, _, _, count := storedComment(t, pool, entryID)
	if count != 0 {
		t.Fatalf("stored %d comments after close, want none", count)
	}
}

func TestFormTargetReadsOnlyAnOpenApprovedTarget(t *testing.T) {
	pool := testdb.Open(t)
	entryID := entry(t, pool, "en", "form-target")
	openComments(t, pool, []string{"post"})
	approved := comment(t, pool, entryID, commentSpec{state: comments.StateApproved})
	target, err := store(pool).FormTarget(t.Context(), entryID, &approved)
	if err != nil {
		t.Fatalf("FormTarget: %v", err)
	}
	if target.EntryID != entryID || target.Lang != "en" || target.Title != "form-target" || target.Parent == nil || target.Parent.ID != approved {
		t.Fatalf("target = %+v, want the entry and approved parent", target)
	}
	pending := comment(t, pool, entryID, commentSpec{state: comments.StatePending})
	if _, err := store(pool).FormTarget(t.Context(), entryID, &pending); !errors.Is(err, comments.ErrNotOpen) {
		t.Fatalf("pending parent FormTarget error = %v, want ErrNotOpen", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE entries SET comments_closed = true WHERE id = $1`, entryID); err != nil {
		t.Fatal(err)
	}
	if _, err := store(pool).FormTarget(t.Context(), entryID, nil); !errors.Is(err, comments.ErrNotOpen) {
		t.Fatalf("closed FormTarget error = %v, want ErrNotOpen", err)
	}
}

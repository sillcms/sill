package livepreview

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/settings"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestStore() (*Store, *clock) {
	c := &clock{t: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	s := NewStore()
	s.now = c.now
	return s, c
}

func in(title string) content.Input { return content.Input{Title: title} }

func TestOutOfOrderRevisionKeepsNewerDraft(t *testing.T) {
	s, _ := newTestStore()
	sess, user, entry := uuid.New(), uuid.New(), uuid.New()
	token, _, err := s.Put(sess, user, entry, in("second"), 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	// The slow first request finishes last.
	late, _, err := s.Put(sess, user, entry, in("first"), 10, 1)
	if err != nil || late != token {
		t.Fatalf("late put: %q %v, want the held token", late, err)
	}
	d, err := s.Open(token)
	if err != nil || d.Input.Title != "second" {
		t.Fatalf("draft = %q %v, want the newer text", d.Input.Title, err)
	}
	if _, _, err := s.Put(sess, user, entry, in("third"), 10, 3); err != nil {
		t.Fatal(err)
	}
	if d, _ = s.Open(token); d.Input.Title != "third" {
		t.Fatalf("draft = %q, want third", d.Input.Title)
	}
}

func TestResendBeforeExpiryRenewsDraft(t *testing.T) {
	s, c := newTestStore()
	sess, user, entry := uuid.New(), uuid.New(), uuid.New()
	token, _, _ := s.Put(sess, user, entry, in("a"), 1, 1)
	c.t = c.t.Add(TTL - time.Minute)
	if _, _, err := s.Put(sess, user, entry, in("a"), 1, 2); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(TTL - time.Minute)
	if _, err := s.Open(token); err != nil {
		t.Fatalf("renewed draft: %v", err)
	}
	c.t = c.t.Add(2 * time.Minute)
	if _, err := s.Open(token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after TTL without a resend: %v, want ErrNotFound", err)
	}
}

func TestExpiredDraftsAreReclaimed(t *testing.T) {
	s, c := newTestStore()
	for range 3 {
		if _, _, err := s.Put(uuid.New(), uuid.New(), uuid.New(), in("x"), 100, 1); err != nil {
			t.Fatal(err)
		}
	}
	c.t = c.t.Add(TTL + time.Second)
	s.Sweep()
	if n, b := s.Stats(); n != 0 || b != 0 {
		t.Fatalf("after sweep: %d drafts, %d bytes, want none", n, b)
	}

	token, _, _ := s.Put(uuid.New(), uuid.New(), uuid.New(), in("y"), 100, 1)
	c.t = c.t.Add(TTL + time.Second)
	if _, err := s.Open(token); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if n, b := s.Stats(); n != 0 || b != 0 {
		t.Fatalf("after open of expired: %d drafts, %d bytes, want none", n, b)
	}
}

func TestSessionCapEvictsOwnOldestOnly(t *testing.T) {
	s, c := newTestStore()
	other := uuid.New()
	otherToken, _, _ := s.Put(other, uuid.New(), uuid.New(), in("theirs"), 10, 1)
	sess, user := uuid.New(), uuid.New()
	var first string
	for i := range MaxSessionDrafts + 5 {
		c.t = c.t.Add(time.Second)
		token, _, err := s.Put(sess, user, uuid.New(), in("mine"), 10, 1)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = token
		}
	}
	if n, _ := s.Stats(); n != MaxSessionDrafts+1 {
		t.Fatalf("holds %d drafts, want %d", n, MaxSessionDrafts+1)
	}
	if _, err := s.Open(first); !errors.Is(err, ErrNotFound) {
		t.Fatal("the session's oldest draft should have been evicted")
	}
	if _, err := s.Open(otherToken); err != nil {
		t.Fatalf("another session's draft was evicted: %v", err)
	}
}

func TestByteBudgetEvictsOwnDraftsAndNeverOthers(t *testing.T) {
	s, c := newTestStore()
	// Other sessions fill all but a little of the budget.
	var others []string
	for range MaxTotalBytes/MaxDraftBytes - 2 {
		tok, _, err := s.Put(uuid.New(), uuid.New(), uuid.New(), in("o"), MaxDraftBytes, 1)
		if err != nil {
			t.Fatal(err)
		}
		others = append(others, tok)
	}
	sess, user := uuid.New(), uuid.New()
	a, _, err := s.Put(sess, user, uuid.New(), in("a"), MaxDraftBytes, 1)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(time.Second)
	b, _, err := s.Put(sess, user, uuid.New(), in("b"), MaxDraftBytes, 1)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(time.Second)
	// The budget is full: this send evicts the session's own oldest.
	if _, _, err := s.Put(sess, user, uuid.New(), in("c"), MaxDraftBytes, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(a); !errors.Is(err, ErrNotFound) {
		t.Fatal("the session's oldest draft should have been evicted")
	}
	if _, err := s.Open(b); err != nil {
		t.Fatal(err)
	}
	for _, tok := range others {
		if _, err := s.Open(tok); err != nil {
			t.Fatalf("another session's draft was evicted: %v", err)
		}
	}
	if _, bytes := s.Stats(); bytes > MaxTotalBytes {
		t.Fatalf("holds %d bytes, over the %d budget", bytes, MaxTotalBytes)
	}
	// A session with nothing of its own to evict cannot push the budget over.
	if _, _, err := s.Put(uuid.New(), uuid.New(), uuid.New(), in("z"), MaxDraftBytes, 1); !errors.Is(err, ErrFull) {
		t.Fatalf("fresh session over a full budget: %v, want ErrFull", err)
	}
	if _, bytes := s.Stats(); bytes > MaxTotalBytes {
		t.Fatalf("holds %d bytes after refusal", bytes)
	}
}

func TestReplacementAndReclamationTrackBytes(t *testing.T) {
	s, _ := newTestStore()
	sess, user, entry := uuid.New(), uuid.New(), uuid.New()
	token, _, _ := s.Put(sess, user, entry, in("a"), 1000, 1)
	if _, _, err := s.Put(sess, user, entry, in("b"), 400, 2); err != nil {
		t.Fatal(err)
	}
	if n, b := s.Stats(); n != 1 || b != 400 {
		t.Fatalf("after replace: %d drafts %d bytes, want 1 and 400", n, b)
	}
	s.Forget(token)
	if n, b := s.Stats(); n != 0 || b != 0 {
		t.Fatalf("after forget: %d %d", n, b)
	}
}

func TestDraftOverSizeLimitIsRefused(t *testing.T) {
	s, _ := newTestStore()
	if _, _, err := s.Put(uuid.New(), uuid.New(), uuid.New(), in("big"), MaxDraftBytes+1, 1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestForgetSessionAndUser(t *testing.T) {
	s, _ := newTestStore()
	user, s1, s2 := uuid.New(), uuid.New(), uuid.New()
	t1, _, _ := s.Put(s1, user, uuid.New(), in("a"), 1, 1)
	t2, _, _ := s.Put(s2, user, uuid.New(), in("b"), 1, 1)
	otherUser := uuid.New()
	t3, _, _ := s.Put(uuid.New(), otherUser, uuid.New(), in("c"), 1, 1)

	s.ForgetSession(otherUser, s1) // not the owner: nothing happens
	if _, err := s.Open(t1); err != nil {
		t.Fatal("another user dropped a draft")
	}
	s.ForgetUserExcept(user, s1)
	if _, err := s.Open(t2); !errors.Is(err, ErrNotFound) {
		t.Fatal("other session's draft should be gone")
	}
	if _, err := s.Open(t1); err != nil {
		t.Fatal("kept session's draft was dropped")
	}
	s.ForgetSession(user, s1)
	if _, err := s.Open(t1); !errors.Is(err, ErrNotFound) {
		t.Fatal("signed-out session's draft should be gone")
	}
	if _, err := s.Open(t3); err != nil {
		t.Fatal("unrelated user's draft was dropped")
	}
	if n, _ := s.Stats(); n != 1 {
		t.Fatalf("%d drafts left, want 1", n)
	}
}

func TestScheduledSweepReclaimsWithoutAnyCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewStore()
		for range 3 {
			if _, _, err := s.Put(uuid.New(), uuid.New(), uuid.New(), in("x"), 100, 1); err != nil {
				t.Fatal(err)
			}
		}
		// Nothing calls the store again: only its own timer can reclaim the drafts.
		time.Sleep(TTL + sweepEvery + time.Second)
		synctest.Wait()
		if n, b := s.Stats(); n != 0 || b != 0 {
			t.Fatalf("after TTL with no calls: %d drafts, %d bytes, want none", n, b)
		}
	})
}

func TestUserByteBudgetSpansSessionsAndSparesOtherUsers(t *testing.T) {
	s, c := newTestStore()
	otherUser := uuid.New()
	theirs, _, err := s.Put(uuid.New(), otherUser, uuid.New(), in("theirs"), MaxDraftBytes, 1)
	if err != nil {
		t.Fatal(err)
	}
	// One user opens many sessions, each under its own draft cap, and together
	// sends far more than the user budget.
	user := uuid.New()
	sessions := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	perUser := MaxUserBytes / MaxDraftBytes
	var tokens []string
	for i := range 3 * perUser {
		c.t = c.t.Add(time.Second)
		tok, _, err := s.Put(sessions[i%len(sessions)], user, uuid.New(), in("mine"), MaxDraftBytes, 1)
		if err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
		tokens = append(tokens, tok)
	}
	if n, b := s.Stats(); b != MaxUserBytes+MaxDraftBytes || n != perUser+1 {
		t.Fatalf("holds %d drafts, %d bytes; want the user's %d bytes plus the other user's draft", n, b, MaxUserBytes)
	}
	for i, tok := range tokens {
		_, err := s.Open(tok)
		kept := i >= len(tokens)-perUser
		if kept && err != nil {
			t.Fatalf("draft %d of the newest %d was evicted: %v", i, perUser, err)
		}
		if !kept && !errors.Is(err, ErrNotFound) {
			t.Fatalf("old draft %d should have been evicted, got %v", i, err)
		}
	}
	if _, err := s.Open(theirs); err != nil {
		t.Fatalf("another user's draft was evicted: %v", err)
	}
}

func TestThemeDraftHasItsOwnTokenPerSession(t *testing.T) {
	s, _ := newTestStore()
	sess, user := uuid.New(), uuid.New()
	entryToken, _, err := s.Put(sess, user, uuid.New(), in("a post"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	theme := func(key string) settings.PublicTheme { return settings.PublicTheme{Key: key} }
	token, _, err := s.PutTheme(sess, user, theme("business"), 10, 2)
	if err != nil || token == entryToken || !IsToken(token) {
		t.Fatalf("theme token = %q, %v; want a live preview token of its own", token, err)
	}
	if again, _, err := s.PutTheme(sess, user, theme("starter"), 10, 3); err != nil || again != token {
		t.Fatalf("second theme = %q, %v; want the held token %q", again, err, token)
	}
	if late, _, err := s.PutTheme(sess, user, theme("business"), 10, 2); err != nil || late != token {
		t.Fatalf("late theme = %q, %v; want the held token", late, err)
	}
	if d, err := s.Open(token); err != nil || d.Theme == nil || d.Theme.Key != "starter" {
		t.Fatalf("theme draft = %+v, %v; want the newest theme", d, err)
	}
	if d, err := s.Open(entryToken); err != nil || d.Theme != nil || d.Input.Title != "a post" {
		t.Fatalf("entry draft = %+v, %v; want the entry untouched", d, err)
	}
	if other, _, err := s.PutTheme(uuid.New(), user, theme("business"), 10, 1); err != nil || other == token {
		t.Fatalf("theme of another session = %q, %v; want a token of its own", other, err)
	}
	s.ForgetSession(user, sess)
	if _, err := s.Open(token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("theme draft after its session ended = %v, want ErrNotFound", err)
	}
}

package livepreview

import (
	"errors"
	"fmt"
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

func TestEachThemeDraftHasItsOwnToken(t *testing.T) {
	s, _ := newTestStore()
	sess, user := uuid.New(), uuid.New()
	entryToken, _, err := s.Put(sess, user, uuid.New(), in("a post"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	put := func(session uuid.UUID, key, accent string) string {
		t.Helper()
		token, _, err := s.PutTheme(session, user, settings.PublicTheme{Key: key, Options: map[string]any{"accent": accent}}, 10)
		if err != nil || !IsToken(token) {
			t.Fatalf("theme token = %q, %v; want a live preview token", token, err)
		}
		return token
	}
	starter := put(sess, "starter", "#0057b8")
	// Another tab, or an answer that comes too late.
	business, green := put(sess, "business", "#0057b8"), put(sess, "starter", "#0a5c36")
	if starter == entryToken || starter == business || starter == green || business == green {
		t.Fatalf("tokens %q, %q, %q and the entry's %q; want one for each", starter, business, green, entryToken)
	}
	for token, want := range map[string][2]string{starter: {"starter", "#0057b8"}, business: {"business", "#0057b8"}, green: {"starter", "#0a5c36"}} {
		if d, err := s.Open(token); err != nil || d.Theme == nil || d.Theme.Key != want[0] || d.Theme.Options["accent"] != want[1] {
			t.Errorf("theme draft = %+v, %v; want %v", d, err, want)
		}
	}
	if again := put(sess, "starter", "#0057b8"); again != starter {
		t.Errorf("the same theme again = %q; want the held token %q", again, starter)
	}
	if d, err := s.Open(entryToken); err != nil || d.Theme != nil || d.Input.Title != "a post" {
		t.Fatalf("entry draft = %+v, %v; want the entry untouched", d, err)
	}
	if other := put(uuid.New(), "starter", "#0057b8"); other == starter {
		t.Fatal("another session got the token of this one")
	}
	s.ForgetSession(user, sess)
	for _, token := range []string{starter, business, green} {
		if _, err := s.Open(token); !errors.Is(err, ErrNotFound) {
			t.Errorf("theme draft after its session ended = %v, want ErrNotFound", err)
		}
	}
}

func TestThemesAndEntriesHaveTheirOwnDraftCaps(t *testing.T) {
	s, clock := newTestStore()
	sess, user := uuid.New(), uuid.New()
	var entries []string
	for range MaxSessionDrafts {
		clock.t = clock.t.Add(time.Second)
		token, _, err := s.Put(sess, user, uuid.New(), in("a post"), 10, 1)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, token)
	}
	var tokens []string
	for i := range MaxSessionDrafts + 5 {
		clock.t = clock.t.Add(time.Second)
		token, _, err := s.PutTheme(sess, user, settings.PublicTheme{Key: "starter", Options: map[string]any{"accent": fmt.Sprintf("#%06x", i)}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	for i, token := range entries {
		if _, err := s.Open(token); err != nil {
			t.Errorf("entry draft %d = %v, want it kept", i, err)
		}
	}
	if _, err := s.Open(tokens[0]); !errors.Is(err, ErrNotFound) {
		t.Errorf("oldest theme = %v, want ErrNotFound", err)
	}
	if _, err := s.Open(tokens[len(tokens)-1]); err != nil {
		t.Errorf("newest theme = %v, want it kept", err)
	}
	if want := 2 * MaxSessionDrafts; len(s.drafts) != want || len(s.tokens) != want || s.bytes != want*10 {
		t.Errorf("%d drafts, %d tokens, %d bytes; want %d of 10 bytes", len(s.drafts), len(s.tokens), s.bytes, want)
	}
}

func TestThemeDraftNeverTakesTheRoomOfAnEntry(t *testing.T) {
	s, _ := newTestStore()
	sess, user := uuid.New(), uuid.New()
	var entries []string
	for range MaxUserBytes / MaxDraftBytes {
		token, _, err := s.Put(sess, user, uuid.New(), in("a post"), MaxDraftBytes, 1)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, token)
	}
	if _, _, err := s.PutTheme(sess, user, settings.PublicTheme{Key: "starter"}, 10); !errors.Is(err, ErrFull) {
		t.Errorf("theme with no room left = %v, want ErrFull", err)
	}
	for i, token := range entries {
		if _, err := s.Open(token); err != nil {
			t.Errorf("entry draft %d = %v, want it kept", i, err)
		}
	}
}

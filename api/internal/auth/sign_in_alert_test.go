package auth

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/testdb"
)

// alertCheck records sign-ins at chosen times and runs their check as the
// worker would.
type alertCheck struct {
	t      *testing.T
	pool   *pgxpool.Pool
	store  *Store
	worker *SignInAlertWorker
	user   uuid.UUID

	mu   sync.Mutex
	told []SignInAlert
}

func newAlertCheck(t *testing.T) *alertCheck {
	t.Helper()
	pool := testdb.Open(t)
	c := &alertCheck{t: t, pool: pool, store: NewStore(pool), user: testdb.User(t, pool, "editor")}
	c.worker = NewSignInAlertWorker(pool, func(_ context.Context, _ pgx.Tx, userID uuid.UUID, a SignInAlert) error {
		if userID != c.user {
			t.Errorf("notified %s, want %s", userID, c.user)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.told = append(c.told, a)
		return nil
	})
	return c
}

// record adds a login history row from ago without checking it.
func (c *alertCheck) record(ago time.Duration, success bool, method string) uuid.UUID {
	c.t.Helper()
	id := uuid.New()
	if _, err := c.pool.Exec(c.t.Context(), `INSERT INTO login_history (id, user_id, email, success, method, created_at)
		VALUES ($1, $2, 'x@example.test', $3, $4, clock_timestamp() - make_interval(secs => $5))`,
		id, c.user, success, method, ago.Seconds()); err != nil {
		c.t.Fatal(err)
	}
	return id
}

func (c *alertCheck) check(id uuid.UUID) {
	c.t.Helper()
	if err := c.worker.Work(c.t.Context(), &river.Job[SignInAlertArgs]{Args: SignInAlertArgs{LoginID: id}}); err != nil {
		c.t.Fatal(err)
	}
}

func (c *alertCheck) fail(n int, ago time.Duration) {
	c.t.Helper()
	for range n {
		c.check(c.record(ago, false, "password"))
	}
}

func (c *alertCheck) open(want int) []SignInAlert {
	c.t.Helper()
	alerts, err := c.store.ListSignInAlerts(c.t.Context(), c.user, 50, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	if len(alerts) != want {
		c.t.Fatalf("open alerts = %+v, want %d", alerts, want)
	}
	return alerts
}

func (c *alertCheck) wantTold(n int) {
	c.t.Helper()
	if len(c.told) != n {
		c.t.Fatalf("notified %d times, want %d: %+v", len(c.told), n, c.told)
	}
}

func TestSignInAlertIsOnePerRun(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(4, time.Minute)
	c.open(0)
	c.fail(1, time.Minute)
	if got := c.open(1)[0]; got.FailedAttempts != 5 || got.SucceededAt != nil {
		t.Errorf("alert = %+v, want 5 failures and no sign-in", got)
	}
	c.wantTold(1)
	c.fail(3, 30*time.Second)
	if got := c.open(1)[0].FailedAttempts; got != 8 {
		t.Errorf("failed attempts = %d, want 8", got)
	}
	c.wantTold(1)
}

func TestSignInAlertSaysWhenASignInFollows(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, 2*time.Minute)
	id := c.open(1)[0].ID
	c.check(c.record(time.Minute, true, "password"))
	got := c.open(1)[0]
	if got.ID != id || got.SucceededAt == nil {
		t.Fatalf("alert = %+v, want %s with a sign-in", got, id)
	}
	c.wantTold(2)
	if c.told[1].ID != id || c.told[1].SucceededAt == nil {
		t.Errorf("second notice = %+v, want the same alert with the sign-in", c.told[1])
	}
	// The next sign-in follows no new run.
	c.check(c.record(30*time.Second, true, "passkey"))
	c.open(1)
	c.wantTold(2)
	// A new run after that sign-in is a new alert.
	c.fail(5, 10*time.Second)
	c.open(2)
	c.wantTold(3)
}

func TestSignInAlertCountsSignInFailuresInTheWindowOnly(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(4, 16*time.Minute)
	c.fail(4, time.Minute)
	c.open(0)
	for _, method := range []string{"reauth_password", "reauth_totp"} {
		c.check(c.record(time.Minute, false, method))
	}
	c.open(0)
	c.check(c.record(time.Second, true, "password"))
	c.open(0)
	c.check(c.record(time.Second, false, "totp"))
	c.open(1)
}

func TestDismissedSignInAlert(t *testing.T) {
	c := newAlertCheck(t)
	late := c.record(0, false, "password")
	c.fail(5, 0)
	alert := c.open(1)[0]
	stranger := testdb.User(t, c.pool, "editor")
	if err := c.store.DismissSignInAlert(t.Context(), stranger, alert.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("someone else's dismissal = %v, want ErrNotFound", err)
	}
	c.open(1)
	for range 2 {
		if err := c.store.DismissSignInAlert(t.Context(), c.user, alert.ID); err != nil {
			t.Fatal(err)
		}
	}
	c.open(0)

	// A check that runs only now, and the owner's sign-in, look back at a run
	// that was already answered.
	c.check(late)
	c.check(c.record(0, true, "password"))
	c.open(0)
	c.wantTold(1)

	c.fail(4, 0)
	c.open(0)
	c.fail(1, 0)
	if got := c.open(1)[0]; got.ID == alert.ID || got.FailedAttempts != 5 {
		t.Errorf("alert after new failures = %+v, want a new one with 5", got)
	}
	c.wantTold(2)
}

func TestSignInAlertTakesInRunsForADay(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, 3*time.Hour)
	c.fail(5, time.Hour)
	if got := c.open(1)[0].FailedAttempts; got != 10 {
		t.Errorf("failed attempts = %d, want both runs' 10", got)
	}
	c.wantTold(1)
	if _, err := c.pool.Exec(t.Context(), `UPDATE sign_in_alerts SET created_at = now() - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	c.fail(5, 0)
	c.open(2)
	c.wantTold(2)
}

func TestOpenSignInAlertTakesInSlowAttempts(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, 3*time.Hour)
	c.fail(1, 2*time.Hour)
	if got := c.open(1)[0]; got.FailedAttempts != 6 || time.Since(got.LastFailedAt) > 121*time.Minute {
		t.Errorf("alert = %+v, want the sixth failure in it", got)
	}
	c.fail(4, 35*time.Minute)
	c.wantTold(1)
	c.check(c.record(time.Minute, true, "password"))
	if got := c.open(1)[0]; got.FailedAttempts != 10 || got.SucceededAt == nil {
		t.Errorf("alert = %+v, want 10 failures and the sign-in after them", got)
	}
	c.wantTold(2)
	c.fail(4, 30*time.Second)
	c.open(1)
}

func TestSignInAlertTakesInAnOlderRunCheckedLate(t *testing.T) {
	c := newAlertCheck(t)
	lone := c.record(5*time.Hour, false, "password")
	before := c.record(4*time.Hour, true, "password")
	var older []uuid.UUID
	for range 5 {
		older = append(older, c.record(2*time.Hour, false, "password"))
	}
	c.fail(5, time.Hour)
	for _, id := range slices.Concat(older, []uuid.UUID{lone, before}) {
		c.check(id)
	}
	if got := c.open(1)[0]; got.FailedAttempts != 10 || got.SucceededAt != nil {
		t.Errorf("alert = %+v, want both runs' 10 failures and no sign-in", got)
	}
	c.wantTold(1)
}

// A sign-in in the middle of what became a run follows no run, also when its
// check comes late or twice.
func TestSignInBeforeTheRunWasCompleteIsNotInTheAlert(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(4, 10*time.Minute)
	early := c.record(9*time.Minute, true, "password")
	c.check(early)
	c.fail(1, 8*time.Minute)
	c.check(early)
	if got := c.open(1)[0]; got.SucceededAt != nil {
		t.Errorf("alert = %+v, want no sign-in", got)
	}
	c.wantTold(1)
}

func TestSignInAlertOpensAtAStricterLockout(t *testing.T) {
	c := newAlertCheck(t)
	if _, err := c.pool.Exec(t.Context(), `UPDATE password_policy SET lockout_attempts = 3, lockout_minutes = 15`); err != nil {
		t.Fatal(err)
	}
	c.fail(2, time.Minute)
	c.open(0)
	c.fail(1, time.Minute)
	if got := c.open(1)[0].FailedAttempts; got != 3 {
		t.Errorf("failed attempts = %d, want 3", got)
	}
}

// The owner may be signed in elsewhere while someone else guesses, and a
// password they type to confirm a change must not pass for that person's way in.
func TestConfirmingAChangeIsNoSignInForTheAlert(t *testing.T) {
	c := newAlertCheck(t)
	c.store.SetSignInAlertJobs(testdb.Jobs(t, c.pool))
	hash, err := hashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.pool.Exec(t.Context(), `UPDATE users SET password_hash = $2 WHERE id = $1`, c.user, hash); err != nil {
		t.Fatal(err)
	}
	c.fail(5, time.Minute)
	if ok, err := c.store.VerifyPassword(t.Context(), c.user, "correct horse battery", LoginMetadata{}); err != nil || !ok {
		t.Fatalf("confirm with the password = %v, %v", ok, err)
	}
	if queued := testdb.QueuedArgs[SignInAlertArgs](t, c.pool, SignInAlertArgs{}.Kind()); len(queued) != 0 {
		t.Errorf("a correct password inside a session queued %d checks, want 0", len(queued))
	}
	c.check(c.record(30*time.Second, true, "reauth_password"))
	c.check(c.record(30*time.Second, true, "reauth_totp"))
	if got := c.open(1)[0]; got.SucceededAt != nil {
		t.Errorf("alert = %+v, want no sign-in", got)
	}
	c.check(c.record(time.Second, true, "password"))
	if got := c.open(1)[0]; got.SucceededAt == nil {
		t.Errorf("alert = %+v, want the sign-in that followed", got)
	}
}

func TestSignInAlertChecksAtOnceOrOutOfOrder(t *testing.T) {
	c := newAlertCheck(t)
	var ids []uuid.UUID
	for i := range 8 {
		ids = append(ids, c.record(time.Minute-time.Duration(i)*time.Second, false, "password"))
	}
	ids = append(ids, c.record(30*time.Second, true, "password"), c.record(29*time.Second, true, "password"))
	slices.Reverse(ids)
	var wg sync.WaitGroup
	errs := make(chan error, 2*len(ids))
	for range 2 {
		for _, id := range ids {
			wg.Go(func() {
				errs <- c.worker.Work(t.Context(), &river.Job[SignInAlertArgs]{Args: SignInAlertArgs{LoginID: id}})
			})
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := c.open(1)[0]; got.FailedAttempts != 8 || got.SucceededAt == nil {
		t.Errorf("alert = %+v, want 8 failures and a sign-in", got)
	}
	if len(c.told) > 2 {
		t.Errorf("notified %d times, want one alert and at most its sign-in", len(c.told))
	}
}

// The sign-in page must not become a way to learn who has an account: an email
// without one gets the same answer and leaves the same work behind.
func TestSignInChecksAreQueuedForUnknownEmailsToo(t *testing.T) {
	pool := testdb.Open(t)
	store := NewStore(pool)
	store.SetSignInAlertJobs(testdb.Jobs(t, pool))
	u := userWithTestPassword(t, pool, store, "known@example.test", RoleEditor)
	queued := func() int {
		t.Helper()
		return len(testdb.QueuedArgs[SignInAlertArgs](t, pool, SignInAlertArgs{}.Kind()))
	}
	for _, email := range []string{u.Email, "nobody@example.test"} {
		before := queued()
		for range 6 {
			if _, err := store.Login(t.Context(), email, "not the password", LoginMetadata{}); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("%s: %v, want ErrInvalidCredentials", email, err)
			}
		}
		if got := queued() - before; got != 6 {
			t.Errorf("%s queued %d checks, want 6", email, got)
		}
	}
	notified := 0
	worker := NewSignInAlertWorker(pool, func(_ context.Context, _ pgx.Tx, userID uuid.UUID, _ SignInAlert) error {
		if userID != u.ID {
			t.Errorf("notified %s, want only %s", userID, u.ID)
		}
		notified++
		return nil
	})
	for _, args := range testdb.QueuedArgs[SignInAlertArgs](t, pool, SignInAlertArgs{}.Kind()) {
		if err := worker.Work(t.Context(), &river.Job[SignInAlertArgs]{Args: args}); err != nil {
			t.Fatal(err)
		}
	}
	if notified != 1 {
		t.Errorf("notified %d times, want 1", notified)
	}
}

// The queue can be behind by more than the window a run is counted in.
func TestSignInCheckedBeforeItsLateFailures(t *testing.T) {
	c := newAlertCheck(t)
	var failed []uuid.UUID
	for range 5 {
		failed = append(failed, c.record(45*time.Minute, false, "password"))
	}
	in := c.record(15*time.Minute, true, "password")
	// Each job runs twice, and the sign-in's both times before any failure's.
	c.check(in)
	c.check(in)
	for range 2 {
		for _, id := range failed {
			c.check(id)
		}
	}
	if got := c.open(1)[0]; got.SucceededAt == nil || got.FailedAttempts != 5 {
		t.Errorf("alert = %+v, want 5 failures and the sign-in", got)
	}
	c.wantTold(2)
	if c.told[1].SucceededAt == nil {
		t.Errorf("told %+v, want the sign-in named", c.told[1])
	}
}

// A sign-in a day after the failures is no part of their run, in any order.
func TestLateFailuresDoNotTakeInASignInADayLater(t *testing.T) {
	c := newAlertCheck(t)
	c.record(2*time.Minute, true, "password")
	c.fail(5, 25*time.Hour)
	if got := c.open(1)[0]; got.SucceededAt != nil {
		t.Errorf("alert = %+v, want no sign-in", got)
	}
}

func TestDismissalAfterASignInDoesNotHideIt(t *testing.T) {
	for _, tt := range []struct {
		name string
		ago  time.Duration
	}{{"right after the failures", 9 * time.Minute}, {"long after the failures", time.Hour}} {
		t.Run(tt.name, func(t *testing.T) {
			c := newAlertCheck(t)
			c.fail(5, tt.ago+time.Minute)
			in := c.record(time.Minute, true, "password")
			if err := c.store.DismissSignInAlert(t.Context(), c.user, c.open(1)[0].ID); err != nil {
				t.Fatal(err)
			}
			c.check(in)
			c.check(in)
			c.wantTold(2)
			if c.told[1].SucceededAt == nil {
				t.Errorf("told %+v, want the sign-in named", c.told[1])
			}
			c.open(0)
		})
	}
}

// The sign-in's check can run after its alert was dismissed and new failures
// opened another one. Each alert takes the sign-in that followed its own failures.
func TestNewerAlertDoesNotTakeAnEarlierSignIn(t *testing.T) {
	for _, tt := range []struct {
		name string
		ago  time.Duration
	}{{"right after the older failures", 175 * time.Minute}, {"long after the older failures", 150 * time.Minute}} {
		t.Run(tt.name, func(t *testing.T) {
			c := newAlertCheck(t)
			c.fail(5, 3*time.Hour)
			older := c.open(1)[0].ID
			in := c.record(tt.ago, true, "password")
			if err := c.store.DismissSignInAlert(t.Context(), c.user, older); err != nil {
				t.Fatal(err)
			}
			if _, err := c.pool.Exec(t.Context(), `UPDATE sign_in_alerts SET dismissed_at = now() - interval '2 hours'`); err != nil {
				t.Fatal(err)
			}
			c.fail(5, time.Hour)
			newer := c.open(1)[0]
			if newer.ID == older || newer.SucceededAt != nil {
				t.Fatalf("alert = %+v, want a new one without a sign-in", newer)
			}

			c.check(in)
			c.wantTold(3)
			if got := c.told[2]; got.ID != older || got.SucceededAt == nil || got.FailedAttempts != 5 {
				t.Errorf("told %+v, want the older alert %s with its 5 failures and the sign-in", got, older)
			}
			c.check(c.record(10*time.Minute, true, "password"))
			c.wantTold(4)
			if got := c.told[3]; got.ID != newer.ID || got.SucceededAt == nil {
				t.Errorf("told %+v, want the newer alert %s with the sign-in after it", got, newer.ID)
			}
		})
	}
}

// The checks of a run of failures can run after its sign-in and after the owner
// dismissed an alert from days before.
func TestALaterDismissalDoesNotHideAFailure(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, 48*time.Hour)
	older := c.open(1)[0].ID
	if _, err := c.pool.Exec(t.Context(), `UPDATE sign_in_alerts SET created_at = now() - interval '48 hours'`); err != nil {
		t.Fatal(err)
	}
	var run []uuid.UUID
	for range 5 {
		run = append(run, c.record(time.Hour, false, "password"))
	}
	c.check(c.record(30*time.Minute, true, "password"))
	if err := c.store.DismissSignInAlert(t.Context(), c.user, older); err != nil {
		t.Fatal(err)
	}
	for _, id := range run {
		c.check(id)
	}
	if got := c.open(1)[0]; got.ID == older || got.SucceededAt == nil {
		t.Errorf("alert = %+v, want a new one that names the sign-in", got)
	}
}

func TestALateCheckOfADismissedAttemptRaisesNothing(t *testing.T) {
	c := newAlertCheck(t)
	c.fail(5, 2*time.Minute)
	late := c.record(time.Minute, false, "password")
	if err := c.store.DismissSignInAlert(t.Context(), c.user, c.open(1)[0].ID); err != nil {
		t.Fatal(err)
	}
	c.check(late)
	c.open(0)
	c.wantTold(1)
}

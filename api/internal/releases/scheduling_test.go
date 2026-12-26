package releases_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// A failed run writes each entry's pin row. The entry write that holds the
// entry first must not meet that write in the opposite order.
func TestFailingAScheduledReleaseLocksItsEntriesBeforeTheirPins(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := t.Context()
	entry := f.entry(t, "failed-release-lock-"+uuid.NewString()[:8], "Locked")
	r := f.releaseOf(t, entry.ID)
	if _, err := f.store.Schedule(ctx, r.ID, time.Now().Add(time.Hour), nil, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE releases SET publish_at = now() - interval '1 minute', scheduled_by = NULL WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}

	writing, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writing.Rollback(ctx) }()
	if _, err := writing.Exec(ctx, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, entry.ID); err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 1)
	go func() { failed <- f.store.PublishScheduled(ctx, r.ID) }()
	waitForReleaseLockWaiter(t, f.pool, failed)
	if _, err := writing.Exec(ctx, `UPDATE release_entries SET pinned_version = pinned_version WHERE entry_id = $1`, entry.ID); err != nil {
		t.Fatalf("the entry write's pin update: %v", err)
	}
	if err := writing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-failed; err != nil {
		t.Fatalf("fail the release: %v", err)
	}
	var status string
	if err := f.pool.QueryRow(ctx, `SELECT status FROM releases WHERE id = $1`, r.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" {
		t.Fatalf("release status = %q, want failed", status)
	}
}

// Scheduling and taking publishing away wait for each other: a schedule that is
// being saved is stopped by the change, and one that comes later is refused.
func TestSchedulingWhilePublishingIsTakenAway(t *testing.T) {
	f := newReleaseFixture(t)
	ctx := t.Context()
	users := auth.NewStore(f.pool)
	admin := &auth.User{Role: auth.RoleAdministrator}
	edits := []auth.Capability{auth.CapEntriesRead, auth.CapEntriesCreate, auth.CapEntriesEditOwn, auth.CapEntriesEditAny}
	publishes := []auth.Capability{auth.CapEntriesPublishOwn, auth.CapEntriesPublishAny}
	soon, later := time.Now().Add(time.Hour), time.Now().Add(24*time.Hour)
	post := content.Input{Type: "post", Slug: "launch", Lang: "en", Title: "Launch"}
	const entryState = `SELECT status FROM entries WHERE id = $1`

	type fixture struct {
		role           auth.RoleDetails
		user           *auth.User
		entry, release uuid.UUID
	}
	ways := []struct {
		name     string
		prepare  func(fx fixture) error
		schedule func(fx fixture) error
		// The state of the entry, or with ofRelease of the release: once the change
		// stopped the schedule, and when the schedule was refused.
		state            string
		ofRelease        bool
		stopped, refused string
	}{
		{
			name: "an entry",
			schedule: func(fx fixture) error {
				_, err := f.content.SetStatusAs(ctx, fx.entry, "scheduled", &later, fx.user)
				return err
			},
			state: entryState, stopped: "draft", refused: "draft",
		},
		{
			name: "a new time for an entry",
			prepare: func(fx fixture) error {
				_, err := f.content.SetStatusAs(ctx, fx.entry, "scheduled", &soon, f.editor)
				return err
			},
			schedule: func(fx fixture) error {
				in := post
				in.PublishAt = &later
				_, err := f.content.Update(ctx, fx.entry, in, fx.user)
				return err
			},
			state: entryState, stopped: "draft", refused: "scheduled",
		},
		{
			name: "a working draft",
			prepare: func(fx fixture) error {
				if _, err := f.content.SetStatusAs(ctx, fx.entry, "published", nil, f.editor); err != nil {
					return err
				}
				in := post
				in.Title = "Next"
				_, err := f.content.Update(ctx, fx.entry, in, f.editor)
				return err
			},
			schedule: func(fx fixture) error {
				_, err := f.content.ScheduleDraft(ctx, fx.entry, later, fx.user)
				return err
			},
			state: `SELECT CASE WHEN publish_at IS NULL THEN 'not scheduled' WHEN needs_review THEN 'needs review' ELSE 'scheduled' END
				FROM entry_drafts WHERE entry_id = $1`,
			stopped: "needs review", refused: "not scheduled",
		},
		{
			name: "a release",
			prepare: func(fx fixture) error {
				_, _, err := f.store.AddEntry(ctx, fx.release, fx.entry, f.editor)
				return err
			},
			schedule: func(fx fixture) error {
				_, err := f.store.Schedule(ctx, fx.release, later, nil, fx.user)
				return err
			},
			state: `SELECT status FROM releases WHERE id = $1`, ofRelease: true, stopped: "failed", refused: "open",
		},
		{
			name: "adding an entry to a release",
			prepare: func(fx fixture) error {
				in := post
				in.Slug = "filler"
				filler, err := f.content.Create(ctx, in, f.editor)
				if err != nil {
					return err
				}
				if _, _, err := f.store.AddEntry(ctx, fx.release, filler.ID, f.editor); err != nil {
					return err
				}
				_, err = f.store.Schedule(ctx, fx.release, later, nil, f.editor)
				return err
			},
			schedule: func(fx fixture) error {
				_, _, err := f.store.AddEntry(ctx, fx.release, fx.entry, fx.user)
				return err
			},
			state: `SELECT status FROM releases WHERE id = $1`, ofRelease: true, stopped: "scheduled", refused: "scheduled",
		},
		{
			name: "choosing a version in a release",
			prepare: func(fx fixture) error {
				if _, _, err := f.store.AddEntry(ctx, fx.release, fx.entry, f.editor); err != nil {
					return err
				}
				_, err := f.store.Schedule(ctx, fx.release, later, nil, f.editor)
				return err
			},
			schedule: func(fx fixture) error {
				_, err := f.store.Use(ctx, fx.release, fx.entry, "latest", fx.user)
				return err
			},
			state: `SELECT status FROM releases WHERE id = $1`, ofRelease: true, stopped: "scheduled", refused: "scheduled",
		},
	}
	changes := map[string]func(fx fixture) error{
		"the role": func(fx fixture) error {
			_, err := users.UpdateRole(ctx, admin, fx.role.Key, auth.RoleInput{Label: fx.role.Label, Capabilities: edits})
			return err
		},
		"the person": func(fx fixture) error {
			off := false
			_, err := users.UpdateUser(ctx, fx.user.ID, auth.UserChange{CanPublish: &off})
			return err
		},
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, way := range ways {
		setUp := func(t *testing.T) fixture {
			t.Helper()
			_, err := f.pool.Exec(ctx, `DELETE FROM releases`)
			must(t, err)
			_, err = f.pool.Exec(ctx, `DELETE FROM entries`)
			must(t, err)
			role, err := users.CreateRole(ctx, admin, auth.RoleInput{Label: uuid.NewString(), Capabilities: append(publishes, edits...)}, "")
			must(t, err)
			user, err := users.CreateUser(ctx, uuid.NewString()+"@example.test", "Dana", role.Key)
			must(t, err)
			entry, err := f.content.Create(ctx, post, f.editor)
			must(t, err)
			release, err := f.store.Create(ctx, "Launch", f.editor)
			must(t, err)
			fx := fixture{role, &user, entry.ID, release.ID}
			if way.prepare != nil {
				must(t, way.prepare(fx))
			}
			return fx
		}
		check := func(t *testing.T, fx fixture, want string) {
			t.Helper()
			id := fx.entry
			if way.ofRelease {
				id = fx.release
			}
			var got string
			must(t, f.pool.QueryRow(ctx, way.state, id).Scan(&got))
			if got != want {
				t.Errorf("state = %s, want %s", got, want)
			}
		}
		for from, take := range changes {
			t.Run(way.name+", while it is taken from "+from, func(t *testing.T) {
				fx := setUp(t)
				holding, err := f.pool.Begin(ctx)
				must(t, err)
				defer func() { _ = holding.Rollback(ctx) }()
				_, err = holding.Exec(ctx, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, fx.entry)
				must(t, err)

				scheduled, taken := make(chan error, 1), make(chan error, 1)
				go func() { scheduled <- way.schedule(fx) }()
				waitForReleaseLockWaiters(t, f.pool, 1, scheduled)
				go func() { taken <- take(fx) }()
				waitForReleaseLockWaiters(t, f.pool, 2, taken)
				must(t, holding.Commit(ctx))
				want := way.stopped
				if err := <-scheduled; errors.Is(err, db.ErrConflict) {
					// A save looks at the entry before it schedules, so the change can go first.
					want = way.refused
				} else {
					must(t, err)
				}
				must(t, <-taken)
				check(t, fx, want)
			})
			t.Run(way.name+", after it was taken from "+from, func(t *testing.T) {
				fx := setUp(t)
				must(t, take(fx))
				if err := way.schedule(fx); !errors.Is(err, db.ErrConflict) {
					t.Errorf("schedule with the rights from before = %v, want a conflict", err)
				}
				check(t, fx, way.refused)
			})
		}
	}
}

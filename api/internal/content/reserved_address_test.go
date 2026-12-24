package content_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

// moving makes a published entry with a change that gives it the returned slug.
// schedule schedules that change, or a release that holds it; stop calls it off.
func (f scheduledFixture) moving(t *testing.T, form string) (e content.Entry, slug string, schedule func() error, stop func()) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	slug = "later-" + uuid.NewString()[:8]
	e, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "today-" + uuid.NewString()[:8], Lang: "en", Title: "Moves"}, f.editor)
	must(err)
	_, err = f.store.SetStatusAs(ctx, e.ID, "published", nil, f.editor)
	must(err)
	in := f.input(e, "Moves")
	in.Slug = slug
	_, err = f.store.Save(ctx, e.ID, in, f.editor, content.SaveOptions{})
	must(err)
	at := time.Now().Add(time.Hour)
	if form == "scheduled change" {
		schedule = func() error { _, err := f.store.ScheduleDraft(ctx, e.ID, at, f.editor); return err }
		return e, slug, schedule, func() { t.Helper(); _, err := f.store.DiscardDraft(ctx, e.ID, f.version(t, e.ID), f.editor); must(err) }
	}
	r, err := f.releases.Create(ctx, "Move", f.editor)
	must(err)
	_, _, err = f.releases.AddEntry(ctx, r.ID, e.ID, f.editor)
	must(err)
	schedule = func() error { _, err := f.releases.Schedule(ctx, r.ID, at, nil, f.editor); return err }
	return e, slug, schedule, func() { t.Helper(); _, err := f.releases.Unschedule(ctx, r.ID, f.editor); must(err) }
}

// movedLater is moving with the change scheduled.
func (f scheduledFixture) movedLater(t *testing.T, form string) (e content.Entry, slug string, stop func()) {
	t.Helper()
	e, slug, schedule, stop := f.moving(t, form)
	if err := schedule(); err != nil {
		t.Fatal(err)
	}
	return e, slug, stop
}

// hold runs sql in a transaction that stays open until the returned func.
func (f scheduledFixture) hold(t *testing.T, sql string, args ...any) (tx pgx.Tx, release func()) {
	t.Helper()
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) })
	if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
	return tx, func() {
		t.Helper()
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// start runs op and returns once it waits for a lock or has ended.
func (f scheduledFixture) start(t *testing.T, op func() error) <-chan error {
	t.Helper()
	var before, waiting int
	count := func(n *int) {
		t.Helper()
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(n); err != nil {
			t.Fatal(err)
		}
	}
	count(&before)
	done := make(chan error, 1)
	go func() { done <- op() }()
	for deadline := time.Now().Add(5 * time.Second); len(done) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if count(&waiting); waiting > before {
			break
		}
	}
	return done
}

// A create that has checked an address but not committed, and a schedule that
// moves another entry there, cannot both succeed.
func TestCreateAndScheduleCannotTakeOneAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		for _, key := range []string{"slug", "translation language"} {
			t.Run(form+" of the "+key, func(t *testing.T) {
				f := newScheduledFixture(t)
				e, slug, schedule, _ := f.moving(t, form)
				in := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Takes it"}
				if key == "translation language" {
					if _, err := f.pool.Exec(t.Context(), `INSERT INTO languages (code, url_prefix) VALUES ('he', 'he') ON CONFLICT (code) DO NOTHING`); err != nil {
						t.Fatal(err)
					}
					if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET lang = 'he' WHERE entry_id = $1`, e.ID); err != nil {
						t.Fatal(err)
					}
					if form == "scheduled release" {
						var releaseID uuid.UUID
						if err := f.pool.QueryRow(t.Context(), `SELECT release_id FROM release_entries WHERE entry_id = $1`, e.ID).Scan(&releaseID); err != nil {
							t.Fatal(err)
						}
						if _, err := f.releases.Use(t.Context(), releaseID, e.ID, "latest", f.editor); err != nil {
							t.Fatal(err)
						}
					}
					in = content.Input{Type: "post", Slug: "other-" + uuid.NewString()[:8], Lang: "he", Title: "Translation", TranslationGroup: &e.TranslationGroup}
				}
				// The new row names its author, so it waits for them after the check.
				_, release := f.hold(t, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, f.reviewer.ID)
				created := f.start(t, func() error { _, err := f.store.Create(t.Context(), in, f.reviewer); return err })
				scheduled := f.start(t, schedule)
				release()
				if err := <-created; err != nil {
					t.Errorf("create, which came first = %v", err)
				}
				if err := <-scheduled; !errors.Is(err, db.ErrConflict) {
					t.Errorf("schedule a move to the address being created = %v, want a conflict", err)
				}
			})
		}
	}
}

func TestCreateWaitsForAScheduleOfItsAddress(t *testing.T) {
	f := newScheduledFixture(t)
	e, slug, _, _ := f.moving(t, "scheduled change")
	tx, commit := f.hold(t, `UPDATE entry_drafts SET publish_at = now() + interval '1 hour' WHERE entry_id = $1`, e.ID)
	if err := content.ReserveAddressesTx(t.Context(), tx, e.ID); err != nil {
		t.Fatal(err)
	}
	created := f.start(t, func() error {
		_, err := f.store.Create(t.Context(), content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Takes it"}, f.author)
		return err
	})
	commit()
	if err := <-created; !errors.Is(err, content.ErrAddressReserved) {
		t.Errorf("create at the address being scheduled = %v, want ErrAddressReserved", err)
	}
}

// Two changes that move to one address were both saved before either was scheduled.
func TestOnlyOneScheduleTakesAnAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			_, slug, first, _ := f.moving(t, "scheduled change")
			second, _, schedule, _ := f.moving(t, form)
			for _, sql := range []string{`UPDATE entry_drafts SET slug = $2 WHERE entry_id = $1`, `UPDATE release_entries SET slug = $2 WHERE entry_id = $1`} {
				if _, err := f.pool.Exec(t.Context(), sql, second.ID, slug); err != nil {
					t.Fatal(err)
				}
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			if err := schedule(); !errors.Is(err, content.ErrAddressReserved) {
				t.Errorf("schedule a second move to the address = %v, want ErrAddressReserved", err)
			}
		})
	}
}

// A scheduled change keeps the address it moves to, so another entry cannot
// take it and make the scheduled publish fail.
func TestScheduledMoveReservesItsAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			ctx := t.Context()
			_, slug, stop := f.movedLater(t, form)
			taking := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Takes it"}
			if _, err := f.store.Create(ctx, taking, f.author); !errors.Is(err, db.ErrConflict) {
				t.Errorf("create at the reserved address = %v, want a conflict", err)
			}
			for _, status := range []string{"draft", "published"} {
				other, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "other-" + uuid.NewString()[:8], Lang: "en", Title: "Other"}, f.editor)
				if err != nil {
					t.Fatal(err)
				}
				if status == "published" {
					if _, err := f.store.SetStatusAs(ctx, other.ID, status, nil, f.editor); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.store.Save(ctx, other.ID, taking, f.editor, content.SaveOptions{}); !errors.Is(err, db.ErrConflict) {
					t.Errorf("move a %s entry to the reserved address = %v, want a conflict", status, err)
				}
			}
			stop()
			if _, err := f.store.Create(ctx, taking, f.author); err != nil {
				t.Errorf("create after the schedule was called off: %v", err)
			}
		})
	}
}

// Taking an entry off the site moves it to its working draft's address, which
// another entry's schedule may have reserved after the draft was saved.
func TestUnpublishDoesNotTakeAReservedAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			ctx := t.Context()
			_, slug, schedule, stop := f.moving(t, form)
			e, _, _, _ := f.moving(t, "scheduled change")
			in := f.input(e, "Moves")
			in.Slug = slug
			if _, err := f.store.Save(ctx, e.ID, in, f.editor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
			if err := schedule(); err != nil {
				t.Fatal(err)
			}
			for _, status := range []string{"draft", "private", "trash"} {
				if _, err := f.store.SetStatusAs(ctx, e.ID, status, nil, f.editor); !errors.Is(err, content.ErrAddressReserved) {
					t.Errorf("status %s for an entry whose draft has the reserved address = %v, want ErrAddressReserved", status, err)
				}
			}
			for _, status := range []string{"draft", "trash"} {
				got, err := f.store.Bulk(ctx, content.BulkInput{IDs: []uuid.UUID{e.ID}, Action: content.BulkStatus, Status: status}, f.editor)
				if err != nil {
					t.Fatal(err)
				}
				if got[0].OK || got[0].Error != content.ErrAddressReserved.Error() {
					t.Errorf("bulk status %s = %+v, want the reserved address as the reason", status, got[0])
				}
			}
			if got, err := f.store.Get(ctx, e.ID); err != nil || got.Status != "published" || got.Slug != e.Slug {
				t.Errorf("entry after the refusals = %s at %q (%v), want published at %q", got.Status, got.Slug, err, e.Slug)
			}
			stop()
			if got, err := f.store.SetStatusAs(ctx, e.ID, "draft", nil, f.editor); err != nil || got.Slug != slug {
				t.Errorf("unpublish after the schedule was called off = %q (%v), want %q", got.Slug, err, slug)
			}
		})
	}
}

// Publishing by hand moves an entry to its working draft's or pin's address,
// which another entry's schedule may have reserved after the draft was saved.
func TestPublishByHandDoesNotTakeAReservedAddress(t *testing.T) {
	for _, form := range []string{"scheduled change", "scheduled release"} {
		t.Run(form, func(t *testing.T) {
			f := newScheduledFixture(t)
			ctx := t.Context()
			holder, slug, schedule, stop := f.moving(t, form)
			if _, err := f.pool.Exec(ctx, `UPDATE entries SET title = 'Reserved holder' WHERE id = $1`, holder.ID); err != nil {
				t.Fatal(err)
			}
			older := func(form string) content.Entry {
				t.Helper()
				e, _, _, _ := f.moving(t, form)
				return e
			}
			drafted, pinned := older("scheduled change"), older("scheduled release")
			for _, e := range []content.Entry{drafted, pinned} {
				if _, err := f.pool.Exec(ctx, `UPDATE entry_drafts SET slug = $2 WHERE entry_id = $1`, e.ID, slug); err != nil {
					t.Fatal(err)
				}
			}
			var releaseID uuid.UUID
			if err := f.pool.QueryRow(ctx, `SELECT release_id FROM release_entries WHERE entry_id = $1`, pinned.ID).Scan(&releaseID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.releases.Use(ctx, releaseID, pinned.ID, "latest", f.editor); err != nil {
				t.Fatal(err)
			}
			if err := schedule(); err != nil {
				t.Fatal(err)
			}

			var conflict content.PublishConflictError
			if _, err := f.releases.Publish(ctx, releaseID, nil, f.editor); !errors.As(err, &conflict) || len(conflict.Blockers) != 1 || conflict.Blockers[0].EntryID != pinned.ID {
				t.Errorf("publish a release with the reserved address = %v, want a blocker for its entry", err)
			} else if strings.Contains(conflict.Blockers[0].Reason, "Reserved holder") {
				t.Errorf("release blocker = %q names the holder, and a release keeps it for others to read", conflict.Blockers[0].Reason)
			}
			if _, err := f.store.PublishDraft(ctx, drafted.ID, f.version(t, drafted.ID), f.editor); !errors.Is(err, content.ErrAddressReserved) {
				t.Errorf("publish a draft with the reserved address = %v, want ErrAddressReserved", err)
			}
			stop()
			if got, err := f.store.PublishDraft(ctx, drafted.ID, f.version(t, drafted.ID), f.editor); err != nil || got.Slug != slug {
				t.Errorf("publish after the schedule was called off = %q (%v), want %q", got.Slug, err, slug)
			}
		})
	}
}

func TestPublishReservedAddressNamesTheHolderOnlyWhenReadable(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	holder, slug, schedule, _ := f.moving(t, "scheduled change")
	if _, err := f.pool.Exec(ctx, `UPDATE entries SET title = 'Reserved holder' WHERE id = $1`, holder.ID); err != nil {
		t.Fatal(err)
	}
	if err := schedule(); err != nil {
		t.Fatal(err)
	}

	mover, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "manual-" + uuid.NewString()[:8], Lang: "en", Title: "Manual move"}, f.author)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetStatusAs(ctx, mover.ID, "published", nil, f.author); err != nil {
		t.Fatal(err)
	}
	edit := f.input(mover, "Manual move change")
	if _, err := f.store.Save(ctx, mover.ID, edit, f.author, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE entry_drafts SET slug = $2 WHERE entry_id = $1`, mover.ID, slug); err != nil {
		t.Fatal(err)
	}

	version := f.version(t, mover.ID)
	authorErr := error(nil)
	if _, authorErr = f.store.PublishDraft(ctx, mover.ID, version, f.author); !errors.Is(authorErr, content.ErrAddressReserved) {
		t.Fatalf("publish as an author who may not read the holder = %v, want ErrAddressReserved", authorErr)
	}
	if authorErr.Error() != content.ErrAddressReserved.Error() || strings.Contains(authorErr.Error(), "Reserved holder") {
		t.Fatalf("error for an author who may not read the holder = %q, want the generic answer", authorErr)
	}
	if _, err := f.store.PublishDraft(ctx, mover.ID, version, f.editor); !errors.Is(err, content.ErrAddressReserved) {
		t.Fatalf("publish as an editor who may read the holder = %v, want ErrAddressReserved", err)
	} else if !strings.Contains(err.Error(), `"Reserved holder"`) {
		t.Fatalf("error for an editor who may read the holder = %q, want the holder named", err)
	}
	writer := &auth.User{ID: f.editor.ID, Role: auth.RoleEditor, Scopes: map[auth.Capability]bool{auth.CapEntriesCreate: true, auth.CapEntriesEditAny: true}}
	in := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "At the reserved address"}
	if _, err := f.store.Create(ctx, in, writer); !errors.Is(err, content.ErrAddressReserved) || err.Error() != content.ErrAddressReserved.Error() {
		t.Fatalf("create with a token without entries:read = %v, want the generic answer", err)
	}
}

// A release reserves the address its pin publishes, not one a later working
// draft moves the entry to.
func TestScheduledReleaseReservesThePinnedAddress(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	if _, err := f.pool.Exec(ctx, `INSERT INTO languages (code, url_prefix) VALUES ('he', 'he') ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	e, slug, schedule, _ := f.moving(t, "scheduled release")
	if err := schedule(); err != nil {
		t.Fatal(err)
	}
	edit := content.Input{Type: "post", Slug: "other-" + uuid.NewString()[:8], Lang: "he", Title: "Moves"}
	if _, err := f.store.Save(ctx, e.ID, edit, f.editor, content.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	var releaseID uuid.UUID
	if err := f.pool.QueryRow(ctx, `SELECT release_id FROM release_entries WHERE entry_id = $1`, e.ID).Scan(&releaseID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.releases.Use(ctx, releaseID, e.ID, "pinned", f.editor); err != nil {
		t.Fatal(err)
	}
	pinned := content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Takes it"}
	if _, err := f.store.Create(ctx, pinned, f.author); !errors.Is(err, db.ErrConflict) {
		t.Errorf("create at the pinned address = %v, want a conflict", err)
	}
	otherLanguage := content.Input{Type: "post", Slug: slug, Lang: "he", Title: "Not pinned"}
	if _, err := f.store.Create(ctx, otherLanguage, f.author); err != nil {
		t.Errorf("create at the pin's slug in the draft's new language: %v", err)
	}
	if _, err := f.releases.Publish(ctx, releaseID, nil, f.editor); err != nil {
		t.Fatal(err)
	}
	var liveType, liveLang, liveSlug string
	if err := f.pool.QueryRow(ctx, `SELECT type, lang, slug FROM entries WHERE id = $1`, e.ID).Scan(&liveType, &liveLang, &liveSlug); err != nil {
		t.Fatal(err)
	}
	if liveType != "post" || liveLang != "en" || liveSlug != slug {
		t.Errorf("release published %s/%s/%s, want post/en/%s", liveType, liveLang, liveSlug, slug)
	}
}

func TestDuplicateAvoidsAReservedAddress(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	moving, slug, _ := f.movedLater(t, "scheduled change")
	source, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "source-" + uuid.NewString()[:8], Lang: "en", Title: "Source"}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE entry_drafts SET slug = $2 WHERE entry_id = $1 AND slug = $3`, moving.ID, source.Slug+"-copy", slug); err != nil {
		t.Fatal(err)
	}
	copied, err := f.store.Duplicate(ctx, source.ID, f.editor)
	if err != nil {
		t.Fatalf("duplicate: %v", err)
	}
	if copied.Slug != source.Slug+"-copy-2" {
		t.Fatalf("copy slug = %q, want %q", copied.Slug, source.Slug+"-copy-2")
	}
}

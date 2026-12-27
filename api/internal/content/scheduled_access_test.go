package content_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/releases"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// scheduledForms are the ways an entry can be due to go live without another
// decision.
var scheduledForms = []string{"scheduled entry", "scheduled change", "scheduled release"}

type scheduledFixture struct {
	pool     *pgxpool.Pool
	store    *content.Store
	releases *releases.Store
	terms    *terms.Store
	// editor may publish anything; withdrawn is an editor whose publishing was
	// withdrawn, so they may edit any entry and publish none. reviewer is a
	// second editor, who took no part in the entry and so may decide its review.
	editor, reviewer, withdrawn, author *auth.User
}

func newScheduledFixture(t *testing.T) scheduledFixture {
	t.Helper()
	pool := testdb.Open(t)
	store := content.NewStore(pool, &testdb.Notifier{})
	f := scheduledFixture{
		pool: pool, store: store, releases: releases.NewStore(pool, store), terms: terms.NewStore(pool, &testdb.Notifier{}),
		editor:    &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor},
		reviewer:  &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor},
		withdrawn: &auth.User{ID: testdb.User(t, pool, "editor"), Role: auth.RoleEditor, PublishingWithdrawn: true},
		author:    &auth.User{ID: testdb.User(t, pool, "author"), Role: auth.RoleAuthor},
	}
	if _, err := pool.Exec(t.Context(), `UPDATE users SET can_publish = false WHERE id = $1`, f.withdrawn.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f scheduledFixture) input(e content.Entry, title string) content.Input {
	return content.Input{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Title: title}
}

// entry makes an entry of the given form, in review and submitted by its
// author, and schedules it when schedule is set.
func (f scheduledFixture) entry(t *testing.T, form string, schedule bool) content.Entry {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "due-" + uuid.NewString()[:8], Lang: "en", Title: "Reviewed"}, f.author)
	must(err)
	if form == "scheduled change" {
		_, err = f.store.SetStatusAs(ctx, e.ID, "published", nil, f.editor)
		must(err)
		_, err = f.store.Save(ctx, e.ID, f.input(e, "Reviewed change"), f.author, content.SaveOptions{})
		must(err)
	}
	_, err = f.store.SubmitForReview(ctx, e.ID, content.ReviewInput{}, f.author)
	must(err)
	at := time.Now().Add(time.Hour)
	switch {
	case form == "scheduled release":
		r, err := f.releases.Create(ctx, "Launch", f.editor)
		must(err)
		_, _, err = f.releases.AddEntry(ctx, r.ID, e.ID, f.editor)
		must(err)
		if schedule {
			_, err = f.releases.Schedule(ctx, r.ID, at, nil, f.editor)
			must(err)
		}
	case !schedule:
	case form == "scheduled change":
		_, err = f.store.ScheduleDraft(ctx, e.ID, at, f.editor)
		must(err)
	default:
		_, err = f.store.SetStatusAs(ctx, e.ID, "scheduled", &at, f.editor)
		must(err)
	}
	e, err = f.store.GetForEdit(ctx, e.ID)
	must(err)
	return e
}

func (f scheduledFixture) tag(t *testing.T) uuid.UUID {
	t.Helper()
	slug := "tag-" + uuid.NewString()[:8]
	term, err := f.terms.Create(t.Context(), terms.Input{Taxonomy: "tag", Slug: slug, Lang: "en", Name: slug})
	if err != nil {
		t.Fatal(err)
	}
	return term.ID
}

// bulk runs a bulk action on one entry and returns that entry's refusal.
func (f scheduledFixture) bulk(t *testing.T, in content.BulkInput, e content.Entry, u *auth.User) error {
	in.IDs = []uuid.UUID{e.ID}
	results, err := f.store.Bulk(t.Context(), in, u)
	if err != nil || results[0].OK {
		return err
	}
	if results[0].Error == "forbidden" {
		return content.ErrForbidden
	}
	return errors.New(results[0].Error)
}

// An entry that is due to go live needs the right to publish it for every
// write that changes what goes out or stops it. The same writes stay open to
// whoever may edit it while nothing is scheduled.
func TestWritesOnScheduledWorkNeedThePublishRight(t *testing.T) {
	f := newScheduledFixture(t)
	writes := []struct {
		name  string
		write func(t *testing.T, e content.Entry, u *auth.User) error
	}{
		{"save", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.Save(t.Context(), e.ID, f.input(e, "Swapped"), u, content.SaveOptions{})
			return err
		}},
		{"autosave", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.Save(t.Context(), e.ID, f.input(e, "Swapped"), u, content.SaveOptions{Autosave: true})
			return err
		}},
		{"set terms", func(t *testing.T, e content.Entry, u *auth.User) error {
			return f.terms.SetEntryTermsBy(t.Context(), e.ID, []uuid.UUID{f.tag(t)}, "", u)
		}},
		{"bulk tag", func(t *testing.T, e content.Entry, u *auth.User) error {
			id := f.tag(t)
			return f.bulk(t, content.BulkInput{Action: content.BulkAddTag, TermID: &id}, e, u)
		}},
		{"bulk author", func(t *testing.T, e content.Entry, u *auth.User) error {
			return f.bulk(t, content.BulkInput{Action: content.BulkSetAuthor, AuthorID: &u.ID}, e, u)
		}},
		{"approve", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.ApproveReview(t.Context(), e.ID, e.Version, new(int), u)
			return err
		}},
		{"request changes", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.RequestChanges(t.Context(), e.ID, "please fix", u)
			return err
		}},
		{"submit for review", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.SubmitForReview(t.Context(), e.ID, content.ReviewInput{}, u)
			return err
		}},
		{"withdraw review", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.WithdrawReview(t.Context(), e.ID, u)
			return err
		}},
		{"delete", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.Delete(t.Context(), e.ID, u)
			return err
		}},
		{"assign a reviewer", func(t *testing.T, e content.Entry, u *auth.User) error {
			_, err := f.store.Assign(t.Context(), e.ID, content.AssignmentInput{ReviewerID: &u.ID}, u)
			return err
		}},
	}
	for _, form := range scheduledForms {
		for _, w := range writes {
			t.Run(form+"/"+w.name, func(t *testing.T) {
				before := f.entry(t, form, true)
				if err := w.write(t, before, f.withdrawn); !errors.Is(err, content.ErrForbidden) {
					t.Errorf("by an editor without the publish right = %v, want ErrForbidden", err)
				}
				after, err := f.store.GetForEdit(t.Context(), before.ID)
				if err != nil {
					t.Fatal(err)
				}
				if after.Version != before.Version || after.Title != before.Title || after.DraftNeedsReview {
					t.Errorf("after the refusal: version %d title %q needs_review %v, want it unchanged", after.Version, after.Title, after.DraftNeedsReview)
				}
				if err := w.write(t, f.entry(t, form, true), f.reviewer); err != nil {
					t.Errorf("by an editor who may publish = %v, want no error", err)
				}
				if err := w.write(t, f.entry(t, form, false), f.withdrawn); err != nil {
					t.Errorf("while nothing is scheduled = %v, want no error", err)
				}
			})
		}
	}
}

// The admin offers a review action, and the editor, only where the write above
// would be accepted.
func TestEntryDetailFlagsFollowTheSchedule(t *testing.T) {
	f := newScheduledFixture(t)
	for _, form := range scheduledForms {
		for _, tc := range []struct {
			schedule bool
			u        *auth.User
			want     bool
		}{{true, f.withdrawn, false}, {true, f.reviewer, true}, {false, f.withdrawn, true}} {
			e, err := f.store.WithReview(t.Context(), f.entry(t, form, tc.schedule), tc.u, true)
			if err != nil {
				t.Fatal(err)
			}
			if *e.CanSave != tc.want || *e.CanDecideReview != tc.want || *e.CanWithdrawReview != tc.want {
				t.Errorf("%s, scheduled %v: can save/decide/withdraw = %v/%v/%v, want %v", form, tc.schedule,
					*e.CanSave, *e.CanDecideReview, *e.CanWithdrawReview, tc.want)
			}
		}
	}
}

func TestDiscardingScheduledWorkNeedsThePublishRight(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	e := f.entry(t, "scheduled change", false)
	r, err := f.releases.Create(ctx, "Launch", f.editor)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.releases.AddEntry(ctx, r.ID, e.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.releases.Schedule(ctx, r.ID, time.Now().Add(time.Hour), nil, f.editor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DiscardDraft(ctx, e.ID, e.Version, f.withdrawn); !errors.Is(err, content.ErrForbidden) {
		t.Errorf("discard a draft in a scheduled release = %v, want ErrForbidden", err)
	}
}

// Whoever loses the entry while their status write waits for it is refused.
func TestStatusIsDecidedOnTheLockedEntry(t *testing.T) {
	f := newScheduledFixture(t)
	for _, status := range []string{"scheduled", "published", "draft", "trash"} {
		t.Run(status, func(t *testing.T) {
			before := f.entry(t, "scheduled entry", true)
			later := time.Now().Add(48 * time.Hour)
			err := testdb.ChangeDuring(t, f.pool, func() error {
				_, err := f.store.SetStatusAs(t.Context(), before.ID, status, &later, f.author)
				return err
			}, `UPDATE entries SET author_id = $2 WHERE id = $1`, before.ID, f.editor.ID)
			if !errors.Is(err, content.ErrForbidden) {
				t.Errorf("status %s after the reassignment = %v, want ErrForbidden", status, err)
			}
			after, err := f.store.Get(t.Context(), before.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != "scheduled" || !after.PublishAt.Equal(*before.PublishAt) {
				t.Errorf("entry = %s at %v, want it still scheduled at %v", after.Status, after.PublishAt, before.PublishAt)
			}
		})
	}
}

// A release that is scheduled while a save waits for the entry is seen by it.
func TestSaveDuringReleaseSchedulingIsRefused(t *testing.T) {
	f := newScheduledFixture(t)
	e := f.entry(t, "scheduled release", false)
	ctx := t.Context()
	releaseID := f.releaseOf(t, e.ID)
	// The scheduling waits for the held entry, and the save queues behind it.
	errs := testdb.Queue(t, f.pool, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, e.ID, func() error {
		_, err := f.releases.Schedule(ctx, releaseID, time.Now().Add(time.Hour), nil, f.editor)
		return err
	}, func() error {
		_, err := f.store.Save(ctx, e.ID, f.input(e, "Swapped"), f.withdrawn, content.SaveOptions{})
		return err
	})
	if errs[0] != nil {
		t.Fatal(errs[0])
	}
	if !errors.Is(errs[1], content.ErrForbidden) {
		t.Errorf("save during the scheduling = %v, want ErrForbidden", errs[1])
	}
}

func (f scheduledFixture) releaseOf(t *testing.T, entryID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(t.Context(), `SELECT release_id FROM release_entries WHERE entry_id = $1`, entryID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Translation status is work tracking, not content: whoever may edit the entry
// may change it, and the schedule and the approval stand whoever does.
func TestTranslationStatusAloneKeepsScheduleAndApproval(t *testing.T) {
	f := newScheduledFixture(t)
	for _, form := range scheduledForms {
		for _, scheduled := range []bool{true, false} {
			for name, u := range map[string]*auth.User{"publisher": f.reviewer, "withdrawn editor": f.withdrawn, "internal caller": nil} {
				t.Run(fmt.Sprintf("%s/scheduled %v/%s", form, scheduled, name), func(t *testing.T) {
					before := f.entry(t, form, scheduled)
					if _, err := f.store.ApproveReview(t.Context(), before.ID, before.Version, new(int), f.reviewer); err != nil {
						t.Fatal(err)
					}
					in := content.Input{Type: before.Type, Slug: before.Slug, Lang: before.Lang, Title: before.Title,
						Body: before.Body, SEO: before.SEO, TranslationStatus: content.TranslationDone}
					after, err := f.store.Save(t.Context(), before.ID, in, u, content.SaveOptions{IfVersion: before.Version})
					if err != nil {
						t.Fatalf("change only the translation status = %v, want no error", err)
					}
					if after.TranslationStatus != content.TranslationDone || after.Title != before.Title || after.Version != before.Version+1 {
						t.Errorf("entry = %q %q at %d, want the status changed, the content kept and version %d",
							after.TranslationStatus, after.Title, after.Version, before.Version+1)
					}
					f.requireApproved(t, before.ID)
					if scheduled {
						f.requireStillDue(t, form, before.ID)
					}
					if _, err := f.store.Save(t.Context(), before.ID, in, u, content.SaveOptions{IfVersion: before.Version}); !errors.As(err, new(content.StaleVersionError)) {
						t.Errorf("the same save again = %v, want a stale version", err)
					}
				})
			}
		}
	}
}

// The status of a live entry without a working draft is stored on the entry,
// so there is no draft to publish afterwards.
func TestTranslationStatusAloneMakesNoWorkingDraft(t *testing.T) {
	f := newScheduledFixture(t)
	e := f.entry(t, "scheduled entry", false)
	if _, err := f.store.SetStatusAs(t.Context(), e.ID, "published", nil, f.editor); err != nil {
		t.Fatal(err)
	}
	in := f.input(e, e.Title)
	in.TranslationStatus = content.TranslationDone
	after, err := f.store.Save(t.Context(), e.ID, in, f.editor, content.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if after.HasDraft || after.TranslationStatus != content.TranslationDone {
		t.Errorf("has draft = %v, status %q, want no draft and done", after.HasDraft, after.TranslationStatus)
	}
}

func TestTranslationStatusWithAnotherChangeNeedsThePublishRight(t *testing.T) {
	f := newScheduledFixture(t)
	for _, form := range scheduledForms {
		t.Run(form, func(t *testing.T) {
			before := f.entry(t, form, true)
			in := f.input(before, "Swapped")
			in.TranslationStatus = content.TranslationDone
			if _, err := f.store.Save(t.Context(), before.ID, in, f.withdrawn, content.SaveOptions{}); !errors.Is(err, content.ErrForbidden) {
				t.Errorf("status with another title = %v, want ErrForbidden", err)
			}
			in.Title = before.Title
			later := time.Now().Add(72 * time.Hour)
			in.PublishAt = &later
			if _, err := f.store.Save(t.Context(), before.ID, in, f.withdrawn, content.SaveOptions{}); !errors.Is(err, content.ErrForbidden) {
				t.Errorf("status with another publish time = %v, want ErrForbidden", err)
			}
		})
	}
}

func (f scheduledFixture) requireApproved(t *testing.T, id uuid.UUID) {
	t.Helper()
	r, err := f.store.WithReview(t.Context(), content.Entry{ID: id, Version: f.version(t, id)}, f.editor, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.ReviewState != content.ReviewApproved {
		t.Errorf("review state = %q, want the approval kept", r.ReviewState)
	}
}

// requireStillDue fails unless the scheduler would publish the entry, as the
// given form, once its time comes.
func (f scheduledFixture) requireStillDue(t *testing.T, form string, id uuid.UUID) {
	t.Helper()
	var due bool
	if err := f.pool.QueryRow(t.Context(), map[string]string{
		"scheduled entry": `SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1 AND status = 'scheduled'
			AND publish_at IS NOT NULL AND scheduled_by IS NOT NULL)`,
		"scheduled change": `SELECT EXISTS (SELECT 1 FROM entry_drafts d JOIN entries e ON e.id = d.entry_id
			WHERE e.id = $1 AND e.status = 'published' AND d.publish_at IS NOT NULL AND d.scheduled_by IS NOT NULL
				AND NOT d.needs_review AND d.scheduled_version = e.version)`,
		"scheduled release": `SELECT EXISTS (SELECT 1 FROM release_entries m JOIN releases r ON r.id = m.release_id
				JOIN entries e ON e.id = m.entry_id
			WHERE e.id = $1 AND r.status = 'scheduled' AND r.publish_at IS NOT NULL AND r.scheduled_by IS NOT NULL
				AND m.release_status = 'scheduled' AND m.pinned_version = e.version AND m.pinned_terms_version = e.terms_version)`,
	}[form], id).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due {
		t.Errorf("the %s is no longer due to go out", form)
	}
}

// Flagging a translation because its source changed, and clearing that flag,
// change no content of the translation, so what is scheduled still goes out.
func TestSourceChangeFlagsKeepTheTranslationsSchedule(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	t.Cleanup(func() { testdb.RemoveLanguages(t, f.pool, "de") })
	if _, err := f.pool.Exec(ctx, `INSERT INTO languages (code, name, url_prefix, active) VALUES ('de', 'Deutsch', 'de', true)
		ON CONFLICT (code) DO UPDATE SET active = true`); err != nil {
		t.Fatal(err)
	}
	for _, form := range scheduledForms {
		t.Run(form, func(t *testing.T) {
			e := f.entry(t, form, false)
			if _, err := f.store.ApproveReview(ctx, e.ID, e.Version, new(int), f.editor); err != nil {
				t.Fatal(err)
			}
			// The entry becomes the German translation of a contributor's source.
			if _, err := f.pool.Exec(ctx, `UPDATE entries SET lang = 'de' WHERE id = $1`, e.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(ctx, `UPDATE entry_drafts SET lang = 'de' WHERE entry_id = $1`, e.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(ctx, `UPDATE release_entries SET lang = 'de' WHERE entry_id = $1`, e.ID); err != nil {
				t.Fatal(err)
			}
			contributor := &auth.User{ID: testdb.User(t, f.pool, "contributor"), Role: auth.RoleContributor}
			sourceID := uuid.New()
			if _, err := f.pool.Exec(ctx, `INSERT INTO entries (id, type, slug, lang, translation_group, title, author_id)
				VALUES ($1, 'post', $2, 'en', $3, 'Source', $4)`, sourceID, "src-"+e.Slug, e.TranslationGroup, contributor.ID); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(time.Hour)
			var err error
			switch form {
			case "scheduled entry":
				_, err = f.store.SetStatusAs(ctx, e.ID, "scheduled", &at, f.editor)
			case "scheduled change":
				_, err = f.store.ScheduleDraft(ctx, e.ID, at, f.editor)
			default:
				_, err = f.releases.Schedule(ctx, f.releaseOf(t, e.ID), at, nil, f.editor)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.Save(ctx, sourceID, content.Input{Type: "post", Slug: "src-" + e.Slug, Lang: "en", Title: "New source"},
				contributor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
			f.requireStillDue(t, form, e.ID)
			f.requireApproved(t, e.ID)
			if _, err := f.store.MarkTranslationUpToDate(ctx, e.ID, f.withdrawn); err != nil {
				t.Fatal(err)
			}
			f.requireStillDue(t, form, e.ID)
			f.requireApproved(t, e.ID)
		})
	}
}

func (f scheduledFixture) version(t *testing.T, id uuid.UUID) int {
	t.Helper()
	var v int
	if err := f.pool.QueryRow(t.Context(), `SELECT version FROM entries WHERE id = $1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// translatedSource makes a source and a translation that sorts before it, both
// by the author, and returns them in that order.
func (f scheduledFixture) translatedSource(t *testing.T) (source, translation content.Entry) {
	t.Helper()
	ensureLanguage(t, f.pool, "de")
	slug := "group-" + uuid.NewString()[:8]
	translation, err := f.store.Create(t.Context(), content.Input{Type: "post", Slug: slug, Lang: "de", Title: "Translation"}, f.author)
	if err != nil {
		t.Fatal(err)
	}
	source, err = f.store.Create(t.Context(), content.Input{Type: "post", Slug: slug, Lang: "en", Title: "Source",
		TranslationGroup: &translation.TranslationGroup}, f.author)
	if err != nil {
		t.Fatal(err)
	}
	return source, translation
}

const lockEntry = `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`

// A save of a source meets a write that locks the source and its translation by
// id. The other write waits for the translation when the save starts, so a save
// that held the source while it waited would deadlock with it.
func TestSourceSaveAgainstWritesThatLockItsTranslation(t *testing.T) {
	inRelease := func(schedule bool) func(*testing.T, scheduledFixture, ...content.Entry) uuid.UUID {
		return func(t *testing.T, f scheduledFixture, entries ...content.Entry) uuid.UUID {
			r, err := f.releases.Create(t.Context(), "Launch", f.editor)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if _, _, err := f.releases.AddEntry(t.Context(), r.ID, e.ID, f.editor); err != nil {
					t.Fatal(err)
				}
			}
			if schedule {
				if _, err := f.releases.Schedule(t.Context(), r.ID, time.Now().Add(time.Hour), nil, f.editor); err != nil {
					t.Fatal(err)
				}
			}
			return r.ID
		}
	}
	scheduled := func(t *testing.T, f scheduledFixture, entries ...content.Entry) uuid.UUID {
		at := time.Now().Add(time.Hour)
		for _, e := range entries {
			if _, err := f.store.SetStatusAs(t.Context(), e.ID, "scheduled", &at, f.editor); err != nil {
				t.Fatal(err)
			}
		}
		return f.author.ID
	}
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, scheduledFixture, ...content.Entry) uuid.UUID
		other func(context.Context, scheduledFixture, uuid.UUID) error
	}{
		{"schedule the release", inRelease(false), func(ctx context.Context, f scheduledFixture, id uuid.UUID) error {
			_, err := f.releases.Schedule(ctx, id, time.Now().Add(time.Hour), nil, f.editor)
			return err
		}},
		{"unschedule the release", inRelease(true), func(ctx context.Context, f scheduledFixture, id uuid.UUID) error {
			_, err := f.releases.Unschedule(ctx, id, f.editor)
			return err
		}},
		{"demote the author", scheduled, func(ctx context.Context, f scheduledFixture, id uuid.UUID) error {
			_, err := auth.NewStore(f.pool).UpdateUserRole(ctx, id, auth.RoleContributor)
			return err
		}},
		{"deactivate the author", scheduled, func(ctx context.Context, f scheduledFixture, id uuid.UUID) error {
			_, err := auth.NewStore(f.pool).DeactivateUser(ctx, id)
			return err
		}},
		{"delete the author", scheduled, func(ctx context.Context, f scheduledFixture, id uuid.UUID) error {
			_, err := auth.NewStore(f.pool).DeleteUser(ctx, id)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduledFixture(t)
			source, translation := f.translatedSource(t)
			id := tc.setup(t, f, source, translation)
			ctx := t.Context()
			errs := testdb.Queue(t, f.pool, lockEntry, translation.ID,
				func() error { return tc.other(ctx, f, id) },
				func() error {
					_, err := f.store.Save(ctx, source.ID, f.input(source, "New source"), f.editor, content.SaveOptions{})
					return err
				})
			if errs[0] != nil || errs[1] != nil {
				t.Errorf("the other write = %v, the save = %v, want both to succeed", errs[0], errs[1])
			}
			f.requireFlagged(t, translation.ID)
		})
	}
}

// A publish and a prune hold the release while they wait for its entries, so a
// delete that held the entries while it cleared the release's owner would
// deadlock with them.
func TestDeletingAUserLocksTheirReleasesBeforeTheirEntries(t *testing.T) {
	f := newScheduledFixture(t)
	e, err := f.store.Create(t.Context(), content.Input{Type: "post", Slug: "owned-" + uuid.NewString()[:8], Lang: "en", Title: "Owned"}, f.author)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.releases.Create(t.Context(), "Launch", f.author)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.releases.AddEntry(t.Context(), r.ID, e.ID, f.editor); err != nil {
		t.Fatal(err)
	}
	testdb.LocksInOrder(t, f.pool, func() error {
		_, err := auth.NewStore(f.pool).DeleteUser(t.Context(), f.author.ID)
		return err
	},
		`SELECT 1 FROM releases WHERE id = $1 FOR NO KEY UPDATE`, r.ID, `SELECT 1 FROM entries WHERE id = $1 FOR NO KEY UPDATE`, e.ID)
	var owned bool
	if err := f.pool.QueryRow(t.Context(), `SELECT owner_id IS NOT NULL FROM releases WHERE id = $1`, r.ID).Scan(&owned); err != nil || owned {
		t.Errorf("the release still has its owner = %v (%v), want it cleared", owned, err)
	}
}

// Every other way new source content goes live flags the translations too.
func TestPublishingASourceLocksItsTranslationsInOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, scheduledFixture, content.Entry) func() error
	}{
		{"publish the draft", func(t *testing.T, f scheduledFixture, e content.Entry) func() error {
			return func() error {
				_, err := f.store.PublishDraft(t.Context(), e.ID, e.Version, f.editor)
				return err
			}
		}},
		{"apply the scheduled draft", func(t *testing.T, f scheduledFixture, e content.Entry) func() error {
			if _, err := f.store.ScheduleDraft(t.Context(), e.ID, time.Now().Add(time.Hour), f.editor); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(t.Context(), `UPDATE entry_drafts SET publish_at = now() - interval '1 minute' WHERE entry_id = $1`, e.ID); err != nil {
				t.Fatal(err)
			}
			return func() error { return f.store.ApplyDueDraft(t.Context(), e.ID) }
		}},
		{"publish the release", func(t *testing.T, f scheduledFixture, e content.Entry) func() error {
			r, err := f.releases.Create(t.Context(), "Launch", f.editor)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.releases.AddEntry(t.Context(), r.ID, e.ID, f.editor); err != nil {
				t.Fatal(err)
			}
			return func() error {
				_, err := f.releases.Publish(t.Context(), r.ID, nil, f.editor)
				return err
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScheduledFixture(t)
			source, translation := f.translatedSource(t)
			if _, err := f.store.SetStatusAs(t.Context(), source.ID, "published", nil, f.editor); err != nil {
				t.Fatal(err)
			}
			source, err := f.store.Save(t.Context(), source.ID, f.input(source, "New source"), f.editor, content.SaveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			testdb.LocksInOrder(t, f.pool, tc.prepare(t, f, source), lockEntry, translation.ID, lockEntry, source.ID)
			f.requireFlagged(t, translation.ID)
		})
	}
}

func (f scheduledFixture) requireFlagged(t *testing.T, id uuid.UUID) {
	t.Helper()
	e, err := f.store.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !e.SourceChanged {
		t.Error("the translation was not flagged, so the write did not reach it")
	}
}

// A bulk schedule refused because the caller's rights changed says so for
// that entry instead of hiding the conflict behind an internal error.
func TestBulkScheduleRefusalGivesTheReason(t *testing.T) {
	f := newScheduledFixture(t)
	ctx := t.Context()
	e, err := f.store.Create(ctx, content.Input{Type: "post", Slug: "bulk-rights-" + uuid.NewString()[:8], Lang: "en", Title: "Rights"}, f.editor)
	if err != nil {
		t.Fatal(err)
	}
	stale := *f.editor
	if _, err := f.pool.Exec(ctx, `UPDATE users SET can_publish = false WHERE id = $1`, f.editor.ID); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour)
	results, err := f.store.Bulk(ctx, content.BulkInput{IDs: []uuid.UUID{e.ID}, Action: content.BulkStatus, Status: "scheduled", PublishAt: &at}, &stale)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].OK || results[0].Error != "what you may publish changed; reload the page and try again" {
		t.Errorf("bulk result = %+v, want the rights-changed refusal", results)
	}
}

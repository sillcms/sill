package content_test

import (
	"errors"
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
	var releaseID uuid.UUID
	if err := f.pool.QueryRow(ctx, `SELECT release_id FROM release_entries WHERE entry_id = $1`, e.ID).Scan(&releaseID); err != nil {
		t.Fatal(err)
	}
	// The scheduling stops at the entry while this transaction holds it, and
	// the save queues behind the scheduling.
	hold, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `SELECT 1 FROM entries WHERE id = $1 FOR UPDATE`, e.ID); err != nil {
		t.Fatal(err)
	}
	scheduled := make(chan error, 1)
	go func() {
		_, err := f.releases.Schedule(ctx, releaseID, time.Now().Add(time.Hour), nil, f.editor)
		scheduled <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if len(scheduled) > 0 {
		t.Fatalf("scheduling did not wait for the entry: %v", <-scheduled)
	}
	saved := make(chan error, 1)
	go func() {
		_, err := f.store.Save(ctx, e.ID, f.input(e, "Swapped"), f.withdrawn, content.SaveOptions{})
		saved <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-scheduled; err != nil {
		t.Fatal(err)
	}
	if err := <-saved; !errors.Is(err, content.ErrForbidden) {
		t.Errorf("save during the scheduling = %v, want ErrForbidden", err)
	}
}

// Translation status is work tracking, not content: whoever may edit the entry
// may change it, and the schedule and the approval stand.
func TestTranslationStatusAloneNeedsOnlyTheEditRight(t *testing.T) {
	f := newScheduledFixture(t)
	for _, form := range scheduledForms {
		t.Run(form, func(t *testing.T) {
			before := f.entry(t, form, true)
			in := content.Input{Type: before.Type, Slug: before.Slug, Lang: before.Lang, Title: before.Title,
				Body: before.Body, SEO: before.SEO, TranslationStatus: content.TranslationDone}
			after, err := f.store.Save(t.Context(), before.ID, in, f.withdrawn, content.SaveOptions{IfVersion: before.Version})
			if err != nil {
				t.Fatalf("change only the translation status = %v, want no error", err)
			}
			if after.TranslationStatus != content.TranslationDone || after.Title != before.Title {
				t.Errorf("entry = %q %q, want the status changed and the content kept", after.TranslationStatus, after.Title)
			}
			f.requireStillDue(t, before.ID)

			in.Title = "Swapped"
			if _, err := f.store.Save(t.Context(), before.ID, in, f.withdrawn, content.SaveOptions{}); !errors.Is(err, content.ErrForbidden) {
				t.Errorf("status with another title = %v, want ErrForbidden", err)
			}
			in.Title = before.Title
			later := time.Now().Add(72 * time.Hour)
			in.PublishAt = &later
			if _, err := f.store.Save(t.Context(), before.ID, in, f.withdrawn, content.SaveOptions{}); err == nil {
				t.Error("status with another publish time was accepted")
			}
		})
	}
}

// requireStillDue fails unless the entry's schedule still matches its version.
func (f scheduledFixture) requireStillDue(t *testing.T, id uuid.UUID) {
	t.Helper()
	var due bool
	if err := f.pool.QueryRow(t.Context(), `SELECT e.status = 'scheduled'
			OR EXISTS (SELECT 1 FROM entry_drafts d WHERE d.entry_id = e.id AND NOT d.needs_review AND d.scheduled_version = e.version)
			OR EXISTS (SELECT 1 FROM release_entries r WHERE r.entry_id = e.id AND r.pinned_version = e.version)
		FROM entries e WHERE e.id = $1`, id).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due {
		t.Error("the schedule no longer matches the entry's version, so it would not go out")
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
				_, err = f.pool.Exec(ctx, `UPDATE release_entries SET release_status = 'scheduled' WHERE entry_id = $1`, e.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			requireKept := func(when string) {
				t.Helper()
				f.requireStillDue(t, e.ID)
				r, err := f.store.WithReview(ctx, content.Entry{ID: e.ID, Version: f.version(t, e.ID)}, f.editor, true)
				if err != nil {
					t.Fatal(err)
				}
				if r.ReviewState != content.ReviewApproved {
					t.Errorf("%s: review state = %q, want the approval kept", when, r.ReviewState)
				}
			}
			if _, err := f.store.Save(ctx, sourceID, content.Input{Type: "post", Slug: "src-" + e.Slug, Lang: "en", Title: "New source"},
				contributor, content.SaveOptions{}); err != nil {
				t.Fatal(err)
			}
			requireKept("after the source changed")
			if _, err := f.store.MarkTranslationUpToDate(ctx, e.ID, f.withdrawn); err != nil {
				t.Fatal(err)
			}
			requireKept("after it was marked up to date")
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

// Package scheduler publishes entries whose scheduled publication time has arrived.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/redirects"
	"gocms/api/internal/releases"
)

// Queue keeps scheduled publishing off the deploy queue, where one static
// build can run for minutes on its single worker.
const Queue = "scheduler"

type PublishDueArgs struct{}

func (PublishDueArgs) Kind() string { return "publish_due_entries" }

func (PublishDueArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue: Queue, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

type Worker struct {
	river.WorkerDefaults[PublishDueArgs]
	pool     *pgxpool.Pool
	notify   deploy.PublicChangeNotifier
	store    *content.Store
	releases *releases.Store
	events   content.EntryEventNotifier
}

func NewWorker(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Worker {
	n := deploy.RequireNotifier(notify)
	store := content.NewStore(pool, n)
	return &Worker{pool: pool, notify: n, store: store, releases: releases.NewStore(pool, store)}
}

// WithEntryEvents makes the worker announce each entry it publishes to n.
func (w *Worker) WithEntryEvents(n content.EntryEventNotifier) *Worker {
	w.events = n
	w.store.WithEntryEvents(n)
	return w
}

// Work publishes due entries, applies due scheduled changes and publishes due
// releases. While the scheduled_publishing site setting is off it does
// nothing, so everything that fell due meanwhile goes out on the first run
// after it is turned back on.
func (w *Worker) Work(ctx context.Context, _ *river.Job[PublishDueArgs]) error {
	var enabled bool
	if err := w.pool.QueryRow(ctx, `SELECT COALESCE((SELECT scheduled_publishing FROM site_settings), true)`).Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	if err := w.publishDueEntries(ctx); err != nil {
		return err
	}
	return errors.Join(w.applyDueDrafts(ctx), w.releases.PublishDue(ctx))
}

func (w *Worker) publishDueEntries(ctx context.Context) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return err
		}
		due, err := lockDueEntriesTx(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE entries e SET status = 'published', published_at = e.publish_at, published_by = e.scheduled_by, version = e.version + 1, updated_at = now()
		WHERE e.id = ANY($1)
		RETURNING e.id, e.type, e.slug, e.lang, e.translation_group, e.title,
			e.author_id, e.version, e.terms_version,
			EXISTS (SELECT 1 FROM menu_items m WHERE m.entry_id = e.id),
			ARRAY(SELECT 'term:' || t.term_id::text FROM entry_terms t WHERE t.entry_id = e.id ORDER BY t.term_id)`, due)
		if err != nil {
			return err
		}
		defer rows.Close()
		var tags []string
		var published []content.Entry
		var ids []uuid.UUID
		for rows.Next() {
			before := content.Entry{Status: "scheduled"}
			var inMenu bool
			var termTags []string
			var termsVersion int
			if err := rows.Scan(&before.ID, &before.Type, &before.Slug, &before.Lang,
				&before.TranslationGroup, &before.Title, &before.AuthorID, &before.Version, &termsVersion,
				&inMenu, &termTags); err != nil {
				return err
			}
			before.TermsVersion = &termsVersion
			after := before
			after.Status = "published"
			published = append(published, after)
			ids = append(ids, before.ID)
			tags = append(tags, content.PublicChangeTags(before, after, false, inMenu, false, termTags)...)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		if len(published) > 0 {
			dropped, err := redirects.DropHomeRedirectsTx(ctx, tx, content.DeclaredModel())
			if err != nil {
				return err
			}
			if dropped {
				tags = append(tags, "redirects")
			}
		}
		// Publishing ends any review round, as content's publish paths do.
		if err := content.EndReviewsTx(ctx, tx, ids); err != nil {
			return err
		}
		if len(tags) > 0 {
			// No actor: the schedule, not a user, published these.
			change := deploy.Change{Kind: deploy.KindPublish, Summary: fmt.Sprintf("Published '%s'", published[0].Title)}
			if len(published) > 1 {
				change.Summary = fmt.Sprintf("Published %d scheduled entries", len(published))
			}
			if err := w.notify.PublicContentChangedTx(ctx, tx, tags, change); err != nil {
				return fmt.Errorf("queue publish: %w", err)
			}
		}
		for _, e := range published {
			if err := adminevents.Publish(ctx, tx, adminevents.Event{
				Type:         adminevents.TypeEntryChanged,
				EntryID:      &e.ID,
				AuthorID:     e.AuthorID,
				Version:      &e.Version,
				TermsVersion: e.TermsVersion,
			}); err != nil {
				return err
			}
		}
		if w.events != nil {
			for _, e := range published {
				if err := w.events.EntryEventTx(ctx, tx, content.EventPublished, e); err != nil {
					return fmt.Errorf("queue webhooks: %w", err)
				}
			}
		}
		return nil
	})
}

// lockDueEntriesTx locks the entries that are due and returns those to publish.
// An entry whose scheduling user may not publish it goes back to draft, where a
// user losing that right puts it, whether or not it is approved. So does one at an
// address the site has since reserved, with the reason as its revision note. The
// others wait while the site requires approval and their current version and terms
// have none.
func lockDueEntriesTx(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	type dueEntry struct {
		ID, AuthorID, ScheduledBy *uuid.UUID
		Type, Slug, Lang          string
	}
	rows, err := tx.Query(ctx, `SELECT id, author_id, scheduled_by, type, slug, lang FROM entries WHERE status = 'scheduled' AND publish_at <= now()
		ORDER BY id FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return nil, err
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[dueEntry])
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(entries))
	for i, e := range entries {
		ids[i] = *e.ID
	}
	approved, err := approvedEntriesTx(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	langs, err := redirects.AllLanguages(ctx, tx)
	if err != nil {
		return nil, err
	}
	var allowed, refused, misplaced []uuid.UUID
	for _, e := range entries {
		u, err := auth.ActiveUserTx(ctx, tx, e.ScheduledBy)
		if err != nil {
			return nil, err
		}
		switch {
		case !auth.CanPublishEntry(u, e.AuthorID):
			refused = append(refused, *e.ID)
		case redirects.EntryPathReserved(redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang}, langs):
			misplaced = append(misplaced, *e.ID)
		case approved[*e.ID]:
			allowed = append(allowed, *e.ID)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE entries SET revision_note = $2 WHERE id = ANY($1)`,
		misplaced, "Not published: "+content.ReservedPathReason); err != nil {
		return nil, err
	}
	return allowed, auth.UnscheduleEntriesTx(ctx, tx, append(refused, misplaced...))
}

// approvedEntriesTx returns which of the locked entries need no approval or have
// one of their current version and terms. It is a statement of its own after the
// lock: a review decision locks the entry without changing it, so the statement
// that takes the lock can miss one committed after that statement began.
func approvedEntriesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM entries WHERE id = ANY($1)
		AND (NOT coalesce((SELECT require_approval FROM site_settings), false)
			OR EXISTS (SELECT 1 FROM entry_reviews r WHERE r.entry_id = entries.id AND r.state = 'approved'
				AND r.approved_version = entries.version
				AND r.approved_terms_version IS NOT DISTINCT FROM entries.terms_version))`, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	approved := make(map[uuid.UUID]bool, len(list))
	for _, id := range list {
		approved[id] = true
	}
	return approved, nil
}

func (w *Worker) applyDueDrafts(ctx context.Context) error {
	rows, err := w.pool.Query(ctx, `SELECT entry_id FROM entry_drafts
		WHERE publish_at <= now() AND NOT needs_review
		ORDER BY publish_at, entry_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	var errs []error
	for _, id := range ids {
		if err := w.store.ApplyDueDraft(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("apply scheduled change %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func PeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Minute), func() (river.JobArgs, *river.InsertOpts) {
		return PublishDueArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

// Package scheduler publishes entries whose scheduled publication time has arrived.
package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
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
	pool   *pgxpool.Pool
	notify deploy.PublicChangeNotifier
	events content.EntryEventNotifier
}

func NewWorker(pool *pgxpool.Pool, notify deploy.PublicChangeNotifier) *Worker {
	return &Worker{pool: pool, notify: deploy.RequireNotifier(notify)}
}

// WithEntryEvents makes the worker announce each entry it publishes to n.
func (w *Worker) WithEntryEvents(n content.EntryEventNotifier) *Worker {
	w.events = n
	return w
}

func (w *Worker) Work(ctx context.Context, _ *river.Job[PublishDueArgs]) error {
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH due AS (
			SELECT id FROM entries WHERE status = 'scheduled' AND publish_at <= now()
			ORDER BY publish_at FOR UPDATE SKIP LOCKED
		)
		UPDATE entries e SET status = 'published', published_at = e.publish_at, version = e.version + 1, updated_at = now()
		FROM due WHERE e.id = due.id
		RETURNING e.id, e.type, e.slug, e.lang, e.translation_group, e.title,
			EXISTS (SELECT 1 FROM menu_items m WHERE m.entry_id = e.id),
			ARRAY(SELECT 'term:' || t.term_id::text FROM entry_terms t WHERE t.entry_id = e.id ORDER BY t.term_id)`)
		if err != nil {
			return err
		}
		defer rows.Close()
		var tags []string
		var published []content.Entry
		for rows.Next() {
			before := content.Entry{Status: "scheduled"}
			var inMenu bool
			var termTags []string
			if err := rows.Scan(&before.ID, &before.Type, &before.Slug, &before.Lang,
				&before.TranslationGroup, &before.Title, &inMenu, &termTags); err != nil {
				return err
			}
			after := before
			after.Status = "published"
			published = append(published, after)
			tags = append(tags, content.TagsForChange(before, after, false)...)
			tags = append(tags, termTags...)
			if inMenu {
				tags = append(tags, "site")
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		if len(tags) > 0 {
			if err := w.notify.PublicContentChangedTx(ctx, tx, tags); err != nil {
				return fmt.Errorf("queue publish: %w", err)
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

func PeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Minute), func() (river.JobArgs, *river.InsertOpts) {
		return PublishDueArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

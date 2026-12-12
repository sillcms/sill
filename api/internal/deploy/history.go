package deploy

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// Kinds of deploy run. A run's kind comes from the changes it publishes: the
// newest change that is not a plain publish wins, so a republish or cache
// clear folded into a run with content edits still shows as such. KindUnknown
// marks runs recorded before kinds were.
const (
	KindUnknown    = "unknown"
	KindPublish    = "publish"
	KindRepublish  = "republish"
	KindHook       = "hook"
	KindCacheClear = "cache_clear"
	KindCachePurge = "cache_purge"
)

// ErrNotFound is returned for a deploy id that does not exist.
var ErrNotFound = db.NotFound("deploy not found")

// ErrCannotRetry refuses to run again a kind nothing in the API starts.
var ErrCannotRetry = db.Conflict("this run cannot be started again")

// ErrStillRunning refuses to retry a run that has not finished.
var ErrStillRunning = db.Conflict("this run has not finished yet")

// Change is one write waiting for the next deploy run. A nil ActorID is the
// system, such as a scheduled publication.
type Change struct {
	Kind    string
	ActorID *uuid.UUID
	Summary string
}

type actorKey struct{}

type changeKey struct{}

// WithActor returns ctx carrying the user whose request is writing. The admin
// API sets it for every signed-in request, so a write's deploy change names
// its actor without each store passing one.
func WithActor(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, actorKey{}, id)
}

// Describe returns ctx carrying the summary of the write about to notify, such
// as "Saved the menu 'Main'".
func Describe(ctx context.Context, summary string) context.Context {
	return WithChange(ctx, Change{Kind: KindPublish, Summary: summary})
}

// WithChange returns ctx carrying the change the next notify records. A nil
// ActorID falls back to the actor from WithActor.
func WithChange(ctx context.Context, c Change) context.Context {
	return context.WithValue(ctx, changeKey{}, c)
}

// HasChange reports whether ctx carries a change from WithChange or Describe.
func HasChange(ctx context.Context) bool {
	_, ok := ctx.Value(changeKey{}).(Change)
	return ok
}

// ChangeFor is the change a write notifying tags records: the change from
// WithChange or Describe, else a count of the tags, with the actor from
// WithActor when the change names none.
func ChangeFor(ctx context.Context, tags []string) Change {
	c, ok := ctx.Value(changeKey{}).(Change)
	if !ok {
		c = Change{Kind: KindPublish, Summary: countSummary(len(uniqueTags(tags)))}
	}
	if c.ActorID == nil {
		if id, ok := ctx.Value(actorKey{}).(uuid.UUID); ok {
			c.ActorID = &id
		}
	}
	return c
}

func countSummary(n int) string {
	if n == 1 {
		return "1 item changed"
	}
	return fmt.Sprintf("%d items changed", n)
}

// RecordChangeTx records c for the next deploy run inside the writing
// transaction. It first key-share locks the purge_generation_state row, the
// first lock in the order lockPendingTx documents; the lock does not block
// other writes, only a worker draining or restoring pending work. A change
// identical to one already pending (same kind, actor and summary) is not
// recorded again, so a write that purges twice, such as a media deletion,
// counts once in the run's summary.
func RecordChangeTx(ctx context.Context, tx pgx.Tx, c Change) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM purge_generation_state WHERE id = true FOR KEY SHARE`); err != nil {
		return fmt.Errorf("record publish change: %w", err)
	}
	_, err := tx.Exec(ctx, `INSERT INTO pending_publish_changes (kind, actor_id, summary)
		SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM pending_publish_changes
			WHERE kind = $1 AND actor_id IS NOT DISTINCT FROM $2 AND summary = $3)`,
		c.Kind, c.ActorID, c.Summary)
	if err != nil {
		return fmt.Errorf("record publish change: %w", err)
	}
	return nil
}

// StartTx records c and queues a publish now, inside tx. A publish already
// queued absorbs it and is moved up to run now, so a run waiting out the
// debounce or a retry backoff does not delay it. A running publish runs once
// more for it.
func (n *Notifier) StartTx(ctx context.Context, tx pgx.Tx, c Change) error {
	if err := RecordChangeTx(ctx, tx, c); err != nil {
		return err
	}
	res, err := n.client.InsertTx(ctx, tx, StaticDeployArgs{Reason: "manual"}, nil)
	if err != nil {
		return err
	}
	if res.UniqueSkippedAsDuplicate && res.Job.State != rivertype.JobStateRunning {
		_, err = n.client.JobRetryTx(ctx, tx, res.Job.ID)
	}
	return err
}

// pendingChange is a drained Change with the time it was written.
type pendingChange struct {
	Change
	id int64
	at time.Time
}

// drainChangesTx takes every pending change, oldest first.
func drainChangesTx(ctx context.Context, tx pgx.Tx) ([]pendingChange, error) {
	rows, err := tx.Query(ctx, `DELETE FROM pending_publish_changes RETURNING id, kind, actor_id, summary, created_at`)
	if err != nil {
		return nil, fmt.Errorf("drain publish changes: %w", err)
	}
	changes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingChange, error) {
		var c pendingChange
		err := row.Scan(&c.id, &c.Kind, &c.ActorID, &c.Summary, &c.at)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("drain publish changes: %w", err)
	}
	// DELETE ... RETURNING has no ORDER BY.
	sort.Slice(changes, func(i, j int) bool {
		if !changes[i].at.Equal(changes[j].at) {
			return changes[i].at.Before(changes[j].at)
		}
		return changes[i].id < changes[j].id
	})
	return changes, nil
}

// restoreChangesTx puts drained changes back after a failed run, keeping
// their times, so the retry is recorded with the same kind, actor and summary.
// An actor deleted since the drain is restored as NULL, as ON DELETE SET NULL
// would have left it.
func restoreChangesTx(ctx context.Context, tx pgx.Tx, changes []pendingChange) error {
	for _, c := range changes {
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_changes (kind, actor_id, summary, created_at)
			VALUES ($1, (SELECT id FROM users WHERE id = $2), $3, $4)`,
			c.Kind, c.ActorID, c.Summary, c.at); err != nil {
			return fmt.Errorf("restore publish changes: %w", err)
		}
	}
	return nil
}

// describeRun picks a run's kind, actor and summary from its drained changes.
// The newest change names the actor and the summary; a run with no recorded
// change counts its tags instead.
func describeRun(reason string, changes []pendingChange, tags []string) Change {
	if len(changes) == 0 {
		if reason == "manual" {
			return Change{Kind: KindRepublish, Summary: "Republished the site"}
		}
		return Change{Kind: KindPublish, Summary: countSummary(len(tags))}
	}
	newest := changes[len(changes)-1]
	run := Change{Kind: KindPublish, ActorID: newest.ActorID, Summary: newest.Summary}
	for _, c := range changes {
		if c.Kind != KindPublish {
			run.Kind = c.Kind
		}
	}
	switch more := len(changes) - 1; more {
	case 0:
	case 1:
		run.Summary += " and 1 more change"
	default:
		run.Summary += fmt.Sprintf(" and %d more changes", more)
	}
	return run
}

// Deploy is one deploy run. DurationMS is set once the run finished.
// FailedPage and FailureReason are set when the static build failed; the
// reason holds no build output, file-system path or environment value. The
// raw error stays in the server log and the deploys.detail column, never in
// the API.
type Deploy struct {
	ID            int64      `json:"id"`
	Kind          string     `json:"kind"`
	Status        string     `json:"status"`
	ActorID       *uuid.UUID `json:"actor_id"`
	ActorName     *string    `json:"actor_name"`
	Summary       string     `json:"summary"`
	PagesTotal    *int       `json:"pages_total"`
	PagesDone     *int       `json:"pages_done"`
	FailedPage    string     `json:"failed_page"`
	FailureReason string     `json:"failure_reason"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	DurationMS    *int64     `json:"duration_ms"`
}

// LiveSite is the run whose output visitors see and, when a newer run
// failed, the newest failed one.
type LiveSite struct {
	Live         *Deploy `json:"live"`
	LatestFailed *Deploy `json:"latest_failed"`
}

const deployCols = `d.id, d.kind, d.status, d.actor_id, u.name, d.summary, d.pages_total, d.pages_done,
	d.failed_page, d.failure_reason, d.started_at, d.finished_at`

const deployFrom = ` FROM deploys d LEFT JOIN users u ON u.id = d.actor_id `

func scanDeploy(row pgx.Row) (Deploy, error) {
	var d Deploy
	if err := row.Scan(&d.ID, &d.Kind, &d.Status, &d.ActorID, &d.ActorName, &d.Summary, &d.PagesTotal,
		&d.PagesDone, &d.FailedPage, &d.FailureReason, &d.StartedAt, &d.FinishedAt); err != nil {
		return Deploy{}, err
	}
	if d.FinishedAt != nil {
		ms := d.FinishedAt.Sub(d.StartedAt).Milliseconds()
		d.DurationMS = &ms
	}
	return d, nil
}

// List returns deploy runs newest first. The caller clamps limit.
func List(ctx context.Context, pool *pgxpool.Pool, limit, offset int) ([]Deploy, error) {
	rows, err := pool.Query(ctx, `SELECT `+deployCols+deployFrom+`ORDER BY d.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list deploys: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Deploy, error) { return scanDeploy(row) })
	if err != nil {
		return nil, fmt.Errorf("list deploys: %w", err)
	}
	return out, nil
}

// Get returns one deploy run, or ErrNotFound.
func Get(ctx context.Context, pool *pgxpool.Pool, id int64) (Deploy, error) {
	d, err := scanDeploy(pool.QueryRow(ctx, `SELECT `+deployCols+deployFrom+`WHERE d.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Deploy{}, ErrNotFound
	}
	if err != nil {
		return Deploy{}, fmt.Errorf("load deploy %d: %w", id, err)
	}
	return d, nil
}

// Live returns the newest successful run and the newest failed run after it.
// Either is nil when there is none.
func Live(ctx context.Context, pool *pgxpool.Pool) (LiveSite, error) {
	var out LiveSite
	live, err := scanDeploy(pool.QueryRow(ctx, `SELECT `+deployCols+deployFrom+`WHERE d.status = 'succeeded' ORDER BY d.id DESC LIMIT 1`))
	var since int64
	switch {
	case err == nil:
		out.Live, since = &live, live.ID
	case !errors.Is(err, pgx.ErrNoRows):
		return LiveSite{}, fmt.Errorf("load live deploy: %w", err)
	}
	failed, err := scanDeploy(pool.QueryRow(ctx, `SELECT `+deployCols+deployFrom+`WHERE d.status = 'failed' AND d.id > $1 ORDER BY d.id DESC LIMIT 1`, since))
	switch {
	case err == nil:
		out.LatestFailed = &failed
	case !errors.Is(err, pgx.ErrNoRows):
		return LiveSite{}, fmt.Errorf("load failed deploy: %w", err)
	}
	return out, nil
}

// RetryChange is the change that runs d's kind again for actor, credited to
// actor as a retry of d. Only a publish or a republish is started here; the
// caller runs a cache clear through its own store. Other kinds return
// ErrCannotRetry.
func RetryChange(d Deploy, actor uuid.UUID) (Change, error) {
	switch d.Kind {
	case KindPublish, KindRepublish:
		return Change{Kind: d.Kind, ActorID: &actor, Summary: RetrySummary(d)}, nil
	}
	return Change{}, ErrCannotRetry
}

// RetrySummary names the run a retry repeats.
func RetrySummary(d Deploy) string {
	return fmt.Sprintf("Retried run %d (%s)", d.ID, d.Summary)
}

// pendingWork reports whether a write landed while a run was in flight.
func pendingWork(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var pending bool
	err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pending_publish_tags) OR EXISTS (SELECT 1 FROM pending_publish_changes)`).Scan(&pending)
	return pending, err
}

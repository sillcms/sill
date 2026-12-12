// Package deploy publishes public content changes through the configured drivers.
//
// Flow: a write that touches published content records its tags in
// pending_publish_tags, bumps their durable purge generations and inserts a
// debounced unique River job in the same transaction. The worker atomically
// drains the pending tags and runs every
// configured publisher. The cache publisher broadcasts purges over PostgreSQL
// NOTIFY, the static publisher rebuilds the static site, and the webhook
// publisher keeps the old signed deploy-hook POST for external exports and CI.
// If more tags arrive while a run is in flight, the job snoozes and runs once more.
package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/botauth"
)

type StaticDeployArgs struct {
	Reason string   `json:"reason"`
	Tags   []string `json:"tags,omitempty"`
}

func (StaticDeployArgs) Kind() string { return "static_deploy" }

func (StaticDeployArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       "deploy",
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{
			// Reason and tags are excluded on purpose: any pending publish absorbs new requests.
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable,
				rivertype.JobStatePending,
				rivertype.JobStateRetryable,
				rivertype.JobStateRunning,
				rivertype.JobStateScheduled,
			},
		},
	}
}

type Settings struct {
	HookURL    string
	HookSecret string
	Debounce   time.Duration
	Signer     *botauth.Signer
}

// PurgeGeneration is the durable generation at which a tag was last purged.
type PurgeGeneration struct {
	Tag        string
	Generation uint64
}

// PublishEvent is one settled batch of content changes.
type PublishEvent struct {
	Reason    string
	Tags      []string
	ChangedAt time.Time
	// static is the render mode the worker read once for this run, so the
	// deploy record and the static publisher agree. Nil means the static
	// publisher reads the mode itself.
	static *staticMode
	// report, when set, receives the static build's page counts.
	report *runReport
}

// runReport is what the static publisher reports back to the deploy record.
type runReport struct {
	pagesTotal *int
	pagesDone  *int
}

type staticMode struct {
	active bool
	err    error
}

// Publisher is implemented by the cache, webhook, static and CDN purge drivers.
type Publisher interface {
	Publish(ctx context.Context, event PublishEvent) error
}

// PublisherFunc adapts a function to Publisher.
type PublisherFunc func(context.Context, PublishEvent) error

func (f PublisherFunc) Publish(ctx context.Context, event PublishEvent) error { return f(ctx, event) }

// ErrHookNotConfigured is safe to show to API callers.
var ErrHookNotConfigured = errors.New("deploy hook is not configured")

// PublicChangeNotifier is told, inside the writing transaction, which publish
// tags a write changed. Every store that can change the public site takes one,
// so a committed write always reaches a publish.
type PublicChangeNotifier interface {
	PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error
}

// NotifierFunc adapts a function to PublicChangeNotifier.
// NotifierFunc(RecordTagsTx) records the tags without queueing a publish job.
type NotifierFunc func(ctx context.Context, tx pgx.Tx, tags []string) error

func (f NotifierFunc) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	return f(ctx, tx, tags)
}

// RequireNotifier returns n and panics when it is nil. Store constructors call
// it, so a store wired without a notifier fails at startup instead of changing
// the public site without republishing it.
func RequireNotifier(n PublicChangeNotifier) PublicChangeNotifier {
	if n == nil || isNilValue(n) {
		panic("deploy: nil PublicChangeNotifier")
	}
	return n
}

// isNilValue reports a typed nil, such as a nil *Notifier or NotifierFunc,
// which compares unequal to nil once wrapped in the interface.
func isNilValue(n any) bool {
	v := reflect.ValueOf(n)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}

// Notifier is the PublicChangeNotifier the server runs with.
type Notifier struct {
	client   *river.Client[pgx.Tx]
	settings Settings
}

func NewNotifier(client *river.Client[pgx.Tx], s Settings) *Notifier {
	return &Notifier{client: client, settings: s}
}

// PublicContentChangedTx records exactly the tags affected by the write, the
// change ChangeFor reads from ctx, and queues the debounced publish job, all
// in the same transaction.
func (n *Notifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	if err := RecordPublicChangeTx(ctx, tx, tags); err != nil {
		return err
	}
	_, err := n.client.InsertTx(ctx, tx, StaticDeployArgs{Reason: "content_changed"},
		&river.InsertOpts{ScheduledAt: time.Now().Add(n.settings.Debounce)})
	return err
}

// RecordPublicChangeTx records tags and the change ChangeFor reads from ctx,
// without queueing a publish job.
func RecordPublicChangeTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	if err := RecordTagsTx(ctx, tx, tags); err != nil {
		return err
	}
	return RecordChangeTx(ctx, tx, ChangeFor(ctx, tags))
}

// RecordTagsTx upserts pending publish tags and bumps their durable purge
// generations. A repeated tag moves changed_at forward to the newest write;
// pending_since keeps the first write's time until a deploy publishes the tag.
func RecordTagsTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	tags = uniqueTags(tags)
	if len(tags) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `WITH tick AS (UPDATE purge_generation_state SET generation = generation + 1 WHERE id = true RETURNING generation)
		INSERT INTO purge_generations (tag, generation)
		SELECT tags.tag, tick.generation FROM unnest($1::text[]) AS tags(tag), tick
		ON CONFLICT (tag) DO UPDATE SET generation = GREATEST(purge_generations.generation, excluded.generation)`, tags); err != nil {
		return err
	}
	for _, tag := range tags {
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_tags (tag) VALUES ($1)
			ON CONFLICT (tag) DO UPDATE SET changed_at = now()`, tag); err != nil {
			return err
		}
	}
	return nil
}

// ReadPurgeGenerations returns the durable generation of every purged tag.
func ReadPurgeGenerations(ctx context.Context, pool *pgxpool.Pool) ([]PurgeGeneration, error) {
	rows, err := pool.Query(ctx, `SELECT tag, generation FROM purge_generations`)
	if err != nil {
		return nil, fmt.Errorf("read purge generations: %w", err)
	}
	defer rows.Close()
	generations := []PurgeGeneration{}
	for rows.Next() {
		var generation PurgeGeneration
		var value int64
		if err := rows.Scan(&generation.Tag, &value); err != nil {
			return nil, fmt.Errorf("read purge generation: %w", err)
		}
		generation.Generation = uint64(value)
		generations = append(generations, generation)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read purge generations: %w", err)
	}
	return generations, nil
}

// LatestPurgeGeneration returns the current durable purge generation. It is
// non-zero before the first content write, so every publish uses the same
// sequence.
func LatestPurgeGeneration(ctx context.Context, pool *pgxpool.Pool) (uint64, error) {
	var generation int64
	if err := pool.QueryRow(ctx, `SELECT generation FROM purge_generation_state WHERE id = true`).Scan(&generation); err != nil {
		return 0, fmt.Errorf("read latest purge generation: %w", err)
	}
	return uint64(generation), nil
}

// Trigger queues a publish now (the admin "Deploy" button).
func (n *Notifier) Trigger(ctx context.Context) error {
	_, err := n.client.Insert(ctx, StaticDeployArgs{Reason: "manual"}, nil)
	return err
}

type Worker struct {
	river.WorkerDefaults[StaticDeployArgs]
	pool       *pgxpool.Pool
	settings   Settings
	publishers []Publisher
}

func NewWorker(pool *pgxpool.Pool, s Settings, publishers ...Publisher) *Worker {
	return &Worker{pool: pool, settings: s, publishers: publishers}
}

// Timeout overrides River's one-minute job default when a static build runs:
// the job may wait for another instance's build to release the lock, then run its own.
func (w *Worker) Timeout(*river.Job[StaticDeployArgs]) time.Duration {
	var build time.Duration
	for _, p := range w.publishers {
		if sp, ok := p.(*StaticPublisher); ok {
			build = max(build, sp.buildTimeout())
		}
	}
	if build == 0 {
		return 0
	}
	return 2*build + time.Minute
}

func (w *Worker) Work(ctx context.Context, job *river.Job[StaticDeployArgs]) error {
	mode, buildsStatic := w.readStaticMode(ctx)
	run, err := w.startRun(ctx, job, buildsStatic)
	if err != nil {
		return err
	}
	changedAt := run.changedAt
	if changedAt.IsZero() {
		changedAt = time.Now()
	}
	report := &runReport{}
	event := PublishEvent{Reason: job.Args.Reason, Tags: run.tags, ChangedAt: changedAt, static: mode, report: report}

	publishErr := w.publish(ctx, event)
	// The job context may have expired with the build; the outcome is still recorded.
	if err := w.finishRun(context.WithoutCancel(ctx), run, publishErr, report); err != nil {
		return errors.Join(publishErr, err)
	}
	if publishErr != nil {
		slog.ErrorContext(ctx, "deploy failed", "event", "deploy.failed", "deploy_id", run.id, "err", publishErr)
		return publishErr
	}
	slog.InfoContext(ctx, "deploy succeeded", "event", "deploy.succeeded", "deploy_id", run.id)

	// A publish that landed while this job ran was deduplicated into it; run again for it.
	pending, err := pendingWork(ctx, w.pool)
	if err != nil {
		return err
	}
	if pending {
		return river.JobSnooze(w.settings.Debounce)
	}
	return nil
}

// startedRun is a deploy run recorded as running, with the pending work it
// drained.
type startedRun struct {
	id        int64
	tags      []string
	drained   []string
	since     map[string]time.Time
	changedAt time.Time
	changes   []pendingChange
}

// runPayload is the pending work a running deploy row holds, so an attempt
// that dies mid-run loses none of it.
type runPayload struct {
	Tags    []payloadTag    `json:"tags"`
	Changes []payloadChange `json:"changes"`
}

type payloadTag struct {
	Tag   string    `json:"tag"`
	Since time.Time `json:"since"`
}

type payloadChange struct {
	ID      int64      `json:"id"`
	Kind    string     `json:"kind"`
	ActorID *uuid.UUID `json:"actor_id"`
	Summary string     `json:"summary"`
	At      time.Time  `json:"at"`
}

// interruptedReason is the failure_reason of a run whose worker stopped
// before recording an outcome.
const interruptedReason = "The run stopped before it finished; a later run took over its changes."

// pendingLockTimeout bounds how long the worker waits for the pending-work
// locks, so a slow writer fails the attempt for River to retry instead of
// stalling the worker. Tests shorten it.
var pendingLockTimeout = "10s"

// lockPendingTx locks the pending tags and changes against writes until tx
// ends, so no write lands between draining one table and the other.
//
// Every transaction takes these locks in one order: the purge_generation_state
// row, then pending_publish_tags, then pending_publish_changes. A write bumps
// or key-share locks the row (RecordTagsTx, RecordChangeTx) before it touches
// either table, and the worker locks the row FOR UPDATE before the tables, so
// a worker restoring tags (which bumps the row) never waits on a write that
// waits on it.
func lockPendingTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, pendingLockTimeout); err != nil {
		return fmt.Errorf("lock pending publish work: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM purge_generation_state WHERE id = true FOR UPDATE`); err != nil {
		return fmt.Errorf("lock pending publish work: %w", err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE pending_publish_tags, pending_publish_changes IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("lock pending publish work: %w", err)
	}
	return nil
}

// startRun, in one transaction, takes back the work of any run left running by
// a worker that died, drains every pending tag and change, and records the run
// as running with what it drained. River job args are immutable, so the
// deploy row is where a later attempt finds the work again.
func (w *Worker) startRun(ctx context.Context, job *river.Job[StaticDeployArgs], buildsStatic bool) (startedRun, error) {
	var r startedRun
	var jobID *int64
	if job.JobRow != nil {
		jobID = &job.ID
	}
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := lockPendingTx(ctx, tx); err != nil {
			return err
		}
		if err := recoverInterruptedTx(ctx, tx, jobID); err != nil {
			return err
		}
		var err error
		if r.drained, r.changedAt, r.since, err = drainPendingTagsTx(ctx, tx); err != nil {
			return err
		}
		if r.changes, err = drainChangesTx(ctx, tx); err != nil {
			return err
		}
		r.tags = uniqueTags(append(append([]string{}, job.Args.Tags...), r.drained...))
		desc := describeRun(job.Args.Reason, r.changes, r.tags)
		payload, err := json.Marshal(newRunPayload(r))
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO deploys (status, static_build, kind, actor_id, summary, job_id, payload)
			VALUES ('running', $1, $2, $3, $4, $5, $6) RETURNING id`,
			buildsStatic, desc.Kind, desc.ActorID, desc.Summary, jobID, payload).Scan(&r.id)
	})
	if err != nil {
		return startedRun{}, fmt.Errorf("start deploy run: %w", err)
	}
	return r, nil
}

func newRunPayload(r startedRun) runPayload {
	p := runPayload{Tags: []payloadTag{}, Changes: []payloadChange{}}
	for _, tag := range r.drained {
		p.Tags = append(p.Tags, payloadTag{Tag: tag, Since: r.since[tag]})
	}
	for _, c := range r.changes {
		p.Changes = append(p.Changes, payloadChange{ID: c.id, Kind: c.Kind, ActorID: c.ActorID, Summary: c.Summary, At: c.at})
	}
	return p
}

// recoverInterruptedTx puts back the work of every run still marked running
// whose River job is not running, or that an earlier attempt of jobID left,
// and marks those runs failed.
func recoverInterruptedTx(ctx context.Context, tx pgx.Tx, jobID *int64) error {
	rows, err := tx.Query(ctx, `SELECT id, payload FROM deploys
		WHERE status = 'running' AND payload IS NOT NULL
		AND (job_id = $1 OR NOT EXISTS (SELECT 1 FROM river_job j WHERE j.id = deploys.job_id AND j.state = 'running'))
		FOR UPDATE`, jobID)
	if err != nil {
		return fmt.Errorf("find interrupted deploys: %w", err)
	}
	type interrupted struct {
		id      int64
		payload runPayload
	}
	runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (interrupted, error) {
		var i interrupted
		err := row.Scan(&i.id, &i.payload)
		return i, err
	})
	if err != nil {
		return fmt.Errorf("find interrupted deploys: %w", err)
	}
	for _, run := range runs {
		tags := make([]string, 0, len(run.payload.Tags))
		since := make(map[string]time.Time, len(run.payload.Tags))
		for _, t := range run.payload.Tags {
			tags = append(tags, t.Tag)
			since[t.Tag] = t.Since
		}
		changes := make([]pendingChange, 0, len(run.payload.Changes))
		for _, c := range run.payload.Changes {
			changes = append(changes, pendingChange{Change: Change{Kind: c.Kind, ActorID: c.ActorID, Summary: c.Summary}, id: c.ID, at: c.At})
		}
		if err := restoreTagsTx(ctx, tx, tags, since); err != nil {
			return err
		}
		if err := restoreChangesTx(ctx, tx, changes); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE deploys SET status = 'failed', finished_at = now(), failure_reason = $2, payload = NULL
			WHERE id = $1`, run.id, interruptedReason); err != nil {
			return fmt.Errorf("mark deploy %d interrupted: %w", run.id, err)
		}
	}
	return nil
}

// finishRun records the run's outcome. A failed run puts its drained work
// back in the same transaction, for River's retry: tags written by newer
// publishes already exist and are kept.
func (w *Worker) finishRun(ctx context.Context, r startedRun, publishErr error, report *runReport) error {
	status, detail, failedPage, reason := "succeeded", "", "", ""
	if publishErr != nil {
		status, detail, reason = "failed", publishErr.Error(), failureReason(publishErr)
		if be, ok := errors.AsType[*BuildError](publishErr); ok {
			failedPage = be.Page
		}
	}
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if publishErr != nil {
			if err := lockPendingTx(ctx, tx); err != nil {
				return err
			}
			if err := restoreTagsTx(ctx, tx, r.drained, r.since); err != nil {
				return fmt.Errorf("restore drained tags: %w", err)
			}
			if err := restoreChangesTx(ctx, tx, r.changes); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE deploys SET status = $2, detail = $3, finished_at = now(), pages_total = $4,
			pages_done = $5, failed_page = $6, failure_reason = $7, payload = NULL WHERE id = $1`,
			r.id, status, detail, report.pagesTotal, report.pagesDone, failedPage, reason)
		if err != nil {
			return fmt.Errorf("record deploy %d: %w", r.id, err)
		}
		return nil
	})
}

// restoreTagsTx puts a drained batch back after a failed publish. Each tag
// keeps the pending_since it was drained with, or an older one written
// meanwhile, so a failing deploy does not make the oldest unpublished change
// look new.
func restoreTagsTx(ctx context.Context, tx pgx.Tx, tags []string, since map[string]time.Time) error {
	if len(tags) == 0 {
		return nil
	}
	if err := RecordTagsTx(ctx, tx, tags); err != nil {
		return err
	}
	names := make([]string, 0, len(since))
	times := make([]time.Time, 0, len(since))
	for tag, at := range since {
		names = append(names, tag)
		times = append(times, at)
	}
	_, err := tx.Exec(ctx, `UPDATE pending_publish_tags p SET pending_since = LEAST(p.pending_since, s.since)
		FROM unnest($1::text[], $2::timestamptz[]) AS s(tag, since) WHERE p.tag = s.tag`, names, times)
	return err
}

// readStaticMode reads the render mode once for a run and reports whether the
// run builds the static site: a static publisher is configured and the site is
// in static mode. The mode is nil when no static publisher reads one. A failed
// read counts as no build; the static publisher then fails the deploy itself.
func (w *Worker) readStaticMode(ctx context.Context) (*staticMode, bool) {
	var mode *staticMode
	builds := false
	for _, p := range w.publishers {
		sp, ok := p.(*StaticPublisher)
		if !ok {
			continue
		}
		if sp.Active == nil {
			builds = true
			continue
		}
		if mode == nil {
			active, err := sp.Active(ctx)
			mode = &staticMode{active: active, err: err}
		}
		if mode.err == nil && mode.active {
			builds = true
		}
	}
	return mode, builds
}

func (w *Worker) publish(ctx context.Context, event PublishEvent) error {
	var errs []error
	for _, publisher := range w.publishers {
		if err := publisher.Publish(ctx, event); err != nil {
			errs = append(errs, stepFailure(publisher, err))
		}
	}
	return errors.Join(errs...)
}

// drainPendingTagsTx takes every currently pending tag inside tx. Each row can
// be returned by only one transaction, even if workers race. It returns the
// tags, the newest change among them and each tag's pending_since.
func drainPendingTagsTx(ctx context.Context, tx pgx.Tx) ([]string, time.Time, map[string]time.Time, error) {
	tags := []string{}
	since := map[string]time.Time{}
	var latest time.Time
	rows, err := tx.Query(ctx, `DELETE FROM pending_publish_tags RETURNING tag, changed_at, pending_since`)
	if err != nil {
		return nil, time.Time{}, nil, fmt.Errorf("drain publish tags: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tag string
		var changedAt, pendingSince time.Time
		if err := rows.Scan(&tag, &changedAt, &pendingSince); err != nil {
			return nil, time.Time{}, nil, fmt.Errorf("drain publish tags: %w", err)
		}
		tags = append(tags, tag)
		since[tag] = pendingSince
		if changedAt.After(latest) {
			latest = changedAt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, nil, fmt.Errorf("drain publish tags: %w", err)
	}
	sort.Strings(tags)
	return tags, latest, since, nil
}

func uniqueTags(tags []string) []string {
	set := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		if tag != "" {
			set[tag] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for tag := range set {
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}

// WebhookPublisher keeps the static-export/CI deploy hook as one publisher.
type WebhookPublisher struct {
	settings Settings
	http     *http.Client
}

func NewWebhookPublisher(s Settings) *WebhookPublisher {
	return &WebhookPublisher{settings: s, http: &http.Client{Timeout: 30 * time.Second}}
}

func (p *WebhookPublisher) Publish(ctx context.Context, event PublishEvent) error {
	if p.settings.HookURL == "" {
		return ErrHookNotConfigured
	}
	tags := uniqueTags(event.Tags)
	if tags == nil {
		tags = []string{}
	}
	body, _ := json.Marshal(map[string]any{
		"event":      "site.content_changed",
		"reason":     event.Reason,
		"changed_at": event.ChangedAt.UTC().Format(time.RFC3339Nano),
		"tags":       tags,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.settings.HookURL, bytes.NewReader(body))
	if err != nil {
		// The parse error quotes the URL, which carries a secret.
		return errors.New("deploy hook: invalid hook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if p.settings.HookSecret != "" {
		SignHook(req, p.settings.HookSecret, body, time.Now())
	}
	if p.settings.Signer != nil {
		p.settings.Signer.SignRequest(req)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		// Hook URLs carry their secret in the path: never log or store the URL.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("deploy hook: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("deploy hook returned %d", resp.StatusCode)
	}
	return nil
}

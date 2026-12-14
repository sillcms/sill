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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/botauth"
)

type StaticDeployArgs struct {
	Reason string   `json:"reason"`
	Tags   []string `json:"tags,omitempty"`
	// RunKind is the deploy history kind the worker records; empty derives it from Reason.
	RunKind string `json:"run_kind,omitempty"`
	// RetryOf identifies the run this publish retries. It joins AddressPurge in
	// the uniqueness key, so repeat retries of that run deduplicate.
	RetryOf int64 `json:"retry_of,omitempty" river:"unique"`
	// AddressPurge and RetryOf are the only arguments in the uniqueness key, so
	// ordinary full publishes absorb one another, retries absorb only retries of
	// the same run, and address purges absorb one another.
	AddressPurge bool `json:"address_purge" river:"unique"`
}

func (StaticDeployArgs) Kind() string { return "static_deploy" }

func (StaticDeployArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       "deploy",
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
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
	// AddressPurge carries the queued job's intent: path tags waiting in the
	// shared pending batch cannot tell an address purge from a full publish
	// that happens to drain them.
	AddressPurge bool
	// static is the render mode the worker read once for this run, so the
	// deploy record and the static publisher agree. Nil means the static
	// publisher reads the mode itself.
	static *staticMode
	// report collects the page counts the static publisher saw; nil outside
	// the worker.
	report *runReport
}

// runReport is what a run's publishers report back for its deploys row.
type runReport struct {
	pagesTotal *int
	pagesDone  *int
}

func (r *runReport) setPages(total, done *int) {
	if r != nil {
		r.pagesTotal, r.pagesDone = total, done
	}
}

// PathsOnly reports an explicit address purge that only drops the cached
// copies of site addresses. A manual or content publish stays a full publish
// even when the tags still pending for it are all path tags. An empty address
// purge is a no-op batch that a full publish already drained. A batch that
// also holds a content change is an ordinary publish.
func (e PublishEvent) PathsOnly() bool {
	if !e.AddressPurge {
		return false
	}
	for _, tag := range e.Tags {
		if !strings.HasPrefix(tag, PathTagPrefix) {
			return false
		}
	}
	return true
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

// PublicContentChangedTx records exactly the tags affected by the write and
// queues the debounced publish job in the same transaction.
func (n *Notifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	if err := RecordTagsTx(ctx, tx, tags); err != nil {
		return err
	}
	args := StaticDeployArgs{Reason: "content_changed"}
	if pathTagsOnly(tags) {
		args.AddressPurge = true
	}
	_, err := n.client.InsertTx(ctx, tx, args,
		&river.InsertOpts{ScheduledAt: time.Now().Add(n.settings.Debounce)})
	return err
}

func pathTagsOnly(tags []string) bool {
	if len(tags) == 0 {
		return false
	}
	for _, tag := range tags {
		if !strings.HasPrefix(tag, PathTagPrefix) {
			return false
		}
	}
	return true
}

// RecordTagsTx upserts pending publish tags and bumps their durable purge
// generations. A repeated tag moves changed_at forward to the newest write;
// pending_since keeps the first write's time until a deploy publishes the tag.
func RecordTagsTx(ctx context.Context, tx pgx.Tx, tags []string) error {
	tags = uniqueTags(tags)
	if len(tags) == 0 {
		return nil
	}
	// prunePurgeGenerationsBatch locks candidates in tag order; keep upserts in
	// the same order so neither writer waits on rows in reverse order.
	if _, err := tx.Exec(ctx, `WITH tick AS (UPDATE purge_generation_state SET generation = generation + 1 WHERE id = true RETURNING generation)
		INSERT INTO purge_generations (tag, generation)
		SELECT tags.tag, tick.generation FROM unnest($1::text[]) AS tags(tag), tick
		ORDER BY tags.tag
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
	return n.trigger(ctx, 0, KindRepublish)
}

// Retry queues a publish now whose run is recorded as kind, either publish or
// republish, and marks it as a retry of runID.
func (n *Notifier) Retry(ctx context.Context, runID int64, kind string) error {
	return n.trigger(ctx, runID, kind)
}

func (n *Notifier) trigger(ctx context.Context, runID int64, kind string) error {
	_, err := n.client.Insert(ctx, StaticDeployArgs{Reason: "manual", RunKind: kind, RetryOf: runID}, nil)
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
	drained, changedAt, since, err := drainPendingTags(ctx, w.pool)
	if err != nil {
		return err
	}
	tags := uniqueTags(append(append([]string{}, job.Args.Tags...), drained...))
	if changedAt.IsZero() {
		changedAt = time.Now()
	}
	report := &runReport{}
	event := PublishEvent{Reason: job.Args.Reason, Tags: tags, ChangedAt: changedAt, AddressPurge: job.Args.AddressPurge, report: report}
	buildsStatic := false
	if !event.PathsOnly() {
		event.static, buildsStatic = w.readStaticMode(ctx)
	}

	// A republish that a queued publish absorbed runs with that job's reason,
	// so it records as a publish.
	kind := KindPublish
	if job.Args.Reason == "manual" {
		kind = KindRepublish
	}
	if job.Args.RunKind != "" {
		kind = job.Args.RunKind
	}
	var deployID int64
	if err := w.pool.QueryRow(ctx, `INSERT INTO deploys (status, static_build, kind) VALUES ('running', $1, $2) RETURNING id`,
		buildsStatic, kind).Scan(&deployID); err != nil {
		if len(drained) > 0 {
			if rerr := restoreTags(context.WithoutCancel(ctx), w.pool, drained, since); rerr != nil {
				err = errors.Join(err, fmt.Errorf("restore drained tags: %w", rerr))
			}
		}
		return err
	}

	publishErr := w.publish(ctx, event)
	if publishErr != nil && len(drained) > 0 {
		// River retries this job with backoff, but River job args are immutable, so
		// put the drained batch back for the next attempt before recording the
		// failed run. Tags written by newer publishes already exist and are kept.
		// The job context may already have ended with a timed-out build.
		if err := restoreTags(context.WithoutCancel(ctx), w.pool, drained, since); err != nil {
			publishErr = errors.Join(publishErr, fmt.Errorf("restore drained tags: %w", err))
		}
	}
	status, detail, reason, page := "succeeded", "", "", ""
	if publishErr != nil {
		// An error chain can name server paths, so detail holds the fixed
		// reason too; the "deploy failed" log line below has the cause.
		reason, page = failureOf(publishErr)
		status, detail = "failed", reason
	}
	// The job context may have expired with the build; the outcome is still recorded.
	if _, err := w.pool.Exec(context.WithoutCancel(ctx), `UPDATE deploys SET status = $2, detail = $3, finished_at = now(),
		pages_total = $4, pages_done = $5, failure_reason = $6, failed_page = $7 WHERE id = $1`,
		deployID, status, detail, report.pagesTotal, report.pagesDone, reason, page); err != nil {
		return err
	}
	if publishErr != nil {
		slog.ErrorContext(ctx, "deploy failed", "event", "deploy.failed", "deploy_id", deployID, "err", publishErr)
		return publishErr
	}
	slog.InfoContext(ctx, "deploy succeeded", "event", "deploy.succeeded", "deploy_id", deployID)

	// A publish that landed while this job ran was deduplicated into it; run again for it.
	var pending int
	if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM pending_publish_tags`).Scan(&pending); err != nil {
		return err
	}
	if pending > 0 {
		return river.JobSnooze(w.settings.Debounce)
	}
	return nil
}

// restoreTags puts a drained batch back after a failed publish. Each tag keeps
// the pending_since it was drained with, or an older one written meanwhile,
// so a failing deploy does not make the oldest unpublished change look new.
func restoreTags(ctx context.Context, pool *pgxpool.Pool, tags []string, since map[string]time.Time) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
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
	})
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
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// drainPendingTags atomically takes every currently pending tag. Each row can
// be returned by only one transaction, even if workers race. It returns the
// tags, the newest change among them and each tag's pending_since.
func drainPendingTags(ctx context.Context, pool *pgxpool.Pool) ([]string, time.Time, map[string]time.Time, error) {
	tags := []string{}
	since := map[string]time.Time{}
	var latest time.Time
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM pending_publish_tags RETURNING tag, changed_at, pending_since`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tag string
			var changedAt, pendingSince time.Time
			if err := rows.Scan(&tag, &changedAt, &pendingSince); err != nil {
				return err
			}
			tags = append(tags, tag)
			since[tag] = pendingSince
			if changedAt.After(latest) {
				latest = changedAt
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, time.Time{}, nil, err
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
	if event.PathsOnly() {
		return nil
	}
	return withReason(ReasonHookFailed, p.publish(ctx, event))
}

func (p *WebhookPublisher) publish(ctx context.Context, event PublishEvent) error {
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

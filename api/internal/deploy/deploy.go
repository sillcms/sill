// Package deploy publishes public content changes through the configured drivers.
//
// Flow: a write that touches published content records its tags and a change
// description in the pending tables, bumps their durable purge generations and
// inserts a debounced unique River job in the same transaction. The worker
// atomically drains the pending work into a running deploy row and runs every
// configured publisher. The cache publisher broadcasts purges over PostgreSQL
// NOTIFY, the static publisher rebuilds the static site, the hook store queues
// each deploy-hook delivery as its own retrying job, and the CDN purge driver
// drops the same tags at the CDN. If more work arrives while a run is in
// flight, the job snoozes and runs once more.
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/adminevents"
	"gocms/api/internal/db"
	"gocms/api/internal/metrics"
)

type StaticDeployArgs struct {
	Reason string   `json:"reason"`
	Tags   []string `json:"tags,omitempty"`
	// AddressPurge is the only argument in the uniqueness key, so full
	// publishes absorb one another and address purges absorb one another,
	// but neither kind absorbs the other.
	AddressPurge bool `json:"address_purge" river:"unique"`
	// Retry is set on a retried run's own job. Its ID makes every retry a
	// separate job, so it never absorbs or is absorbed by another publish.
	Retry *RetryRun `json:"retry,omitempty" river:"unique"`
}

// RetryRun is a past run queued again under the caller's name. It travels in
// its job rather than in pending_publish_changes, because the worker folds
// every pending change into one run credited to the newest.
type RetryRun struct {
	ID uuid.UUID `json:"id"`
	// Of is the deploys row the caller asked to run again.
	Of      int64      `json:"of,omitempty"`
	Kind    string     `json:"kind"`
	ActorID *uuid.UUID `json:"actor_id"`
	Summary string     `json:"summary"`
	// ImpersonatorID is the administrator who asked for the retry while
	// viewing as ActorID.
	ImpersonatorID *uuid.UUID `json:"impersonator_id,omitempty"`
	// HostConnectionID is the stored publishing connection at the time of the retry.
	HostConnectionID *uuid.UUID `json:"host_connection_id,omitempty"`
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
	Debounce time.Duration
	// HostFromEnvironment says the server's configuration names the publishing
	// host, so a publish by hand is not queued for a stored connection.
	HostFromEnvironment bool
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
	// ActorID and Summary name the newest change the batch publishes, for
	// history rows that publishers record themselves. Both are zero for a
	// batch that did not come from a named change.
	ActorID *uuid.UUID
	Summary string
	// HostConnectionID is the stored publishing connection that the newest
	// publish by hand in the batch was queued for. It is nil for a batch that
	// holds none.
	HostConnectionID *uuid.UUID
	// jobID is the River job that runs the batch and lastChange the id of the
	// newest pending change in it, so a publisher can tell a retried batch from
	// a new one. jobID is zero outside a job.
	jobID      int64
	lastChange int64
	// static is the render mode the worker read once for this run, so the
	// deploy record and the static publisher agree. Nil means the static
	// publisher reads the mode itself.
	static *staticMode
	// buildLocked says the worker holds the static build lock for this run.
	buildLocked bool
	// report collects the page counts the static publisher saw; nil outside
	// the worker.
	report *runReport
	// runID is this run's deploys row. retryOf is the failed run a manual
	// retry belongs to, zero for an ordinary publish. pagesConfigured says the
	// run includes the Pages publisher. pagesProject and pagesSiteURL are the
	// settings a retry must match before reusing a failed upload's build.
	runID           int64
	retryOf         int64
	pagesConfigured bool
	pagesProject    string
	pagesSiteURL    string
}

// runReport is what a run's publishers report back for its deploys row.
type runReport struct {
	pagesTotal      *int
	pagesDone       *int
	staticSucceeded bool
	uploadSkipped   bool
}

func (r *runReport) setUploadSkipped() {
	if r != nil {
		r.uploadSkipped = true
	}
}

func (r *runReport) setPages(total, done *int) {
	if r != nil {
		r.pagesTotal, r.pagesDone = total, done
	}
}

func (r *runReport) setStaticSucceeded() {
	if r != nil {
		r.staticSucceeded = true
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

// Publisher is implemented by the cache, static, deploy-hook and CDN purge drivers.
type Publisher interface {
	Publish(ctx context.Context, event PublishEvent) error
}

// PublisherFunc adapts a function to Publisher.
type PublisherFunc func(context.Context, PublishEvent) error

func (f PublisherFunc) Publish(ctx context.Context, event PublishEvent) error { return f(ctx, event) }

// KindTagsOnly, as the Kind of the Change a write passes, records the tags
// without a change of their own. A follow-up purge of a write that already
// named its change uses it, so the write is not counted twice.
const KindTagsOnly = "tags_only"

// KindRepurge, as the Kind of the Change a write passes, records a marker
// that no run counts or names. A run that drains only markers repeats the
// purge of a change that has a history row already, so the worker records it as
// KindCachePurge, which history lists only when it fails. It is separate from
// KindTagsOnly so a purge that has no earlier run to repeat, such as a cache
// clear, still runs as a retryable publish: KindTagsOnly leaves a marker too,
// which no run counts or names but which keeps a batch from being a re-purge.
const KindRepurge = "repurge"

// Change is the write a pending publish records. A nil ActorID is the system;
// an empty Summary is a write that does not name its change yet.
type Change struct {
	Kind    string
	ActorID *uuid.UUID
	Summary string
	// EntryID is the entry the change is about, when there is one. It has no
	// foreign key: the short-lived row can outlive the entry.
	EntryID *uuid.UUID
	// ImpersonatorID is the administrator who made the write while viewing
	// the admin as ActorID; nil otherwise.
	ImpersonatorID *uuid.UUID
	// HostConnectionID is the stored publishing connection a publish by hand is
	// for. TriggerTx and RetryTx set it.
	HostConnectionID *uuid.UUID
}

// PublicChangeNotifier is told, inside the writing transaction, which publish
// tags a write changed. Every store that can change the public site takes one,
// so a committed write always reaches a publish. A writer that can name its
// change passes it as the optional fourth argument; other writes are counted
// without an actor or summary.
type PublicChangeNotifier interface {
	PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...Change) error
}

// NotifierFunc adapts a function to PublicChangeNotifier.
// NotifierFunc(RecordTagsTx) records the tags without queueing a publish job
// or recording a change.
type NotifierFunc func(ctx context.Context, tx pgx.Tx, tags []string) error

func (f NotifierFunc) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, _ ...Change) error {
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

// PublicContentChangedTx records exactly the tags affected by the write, its
// change and the debounced publish job in the same transaction.
func (n *Notifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...Change) error {
	if err := RecordPublicChangeTx(ctx, tx, tags, changes...); err != nil {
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

// RecordPublicChangeTx records tags and one change without queueing a publish
// job. A write with no explicit change is recorded as an unnamed publish. A
// KindTagsOnly write leaves a marker that is neither counted nor named, so a
// run that drains it with a KindRepurge marker is not taken for a re-purge.
func RecordPublicChangeTx(ctx context.Context, tx pgx.Tx, tags []string, changes ...Change) error {
	if err := RecordTagsTx(ctx, tx, tags); err != nil {
		return err
	}
	change := Change{Kind: KindPublish}
	if len(changes) > 0 {
		change = changes[0]
		if change.Kind == KindRepurge {
			change = Change{Kind: KindRepurge}
		}
		if change.Kind == "" {
			change.Kind = KindPublish
		}
	}
	return RecordChangeTx(ctx, tx, change)
}

// RecordChangeTx records a change in the writing transaction.
// A change that does not name its impersonator takes the one in ctx.
func RecordChangeTx(ctx context.Context, tx pgx.Tx, change Change) error {
	if change.ImpersonatorID == nil {
		change.ImpersonatorID = ImpersonatorFrom(ctx)
	}
	_, err := tx.Exec(ctx, `INSERT INTO pending_publish_changes (kind, actor_id, summary, impersonator_id, host_connection_id, entry_id)
		VALUES ($1, $2, $3, $4, $5, $6)`, change.Kind, change.ActorID, change.Summary, change.ImpersonatorID, change.HostConnectionID, change.EntryID)
	return err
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

// PurgeChannel is the PostgreSQL channel on which every API process hears page
// cache purges and SettingsChanged.
const PurgeChannel = "sitecache_purge"

// SettingsChanged is the message on PurgeChannel that makes a process reload its
// settings without a purge.
const SettingsChanged = "settings"

// ReloadSettingsTx makes every API process reload its settings when tx commits.
// It is for a setting that changes how the front door answers but no page, or
// for a settings answer that cannot wait for the debounced publish. A write
// that changes a page calls the notifier, whose purge reloads settings too.
func ReloadSettingsTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, PurgeChannel, SettingsChanged); err != nil {
		return fmt.Errorf("announce changed settings: %w", err)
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

// RaisePurgeGeneration moves the durable purge generation past seen, the
// generation a shared page cache has reached, and records tag as purged there.
// It does nothing unless the durable generation is behind, which happens when
// the database was replaced by an older copy; purges at generations the cache
// has already passed would leave its pages in place.
func RaisePurgeGeneration(ctx context.Context, pool *pgxpool.Pool, seen uint64, tag string) error {
	if _, err := pool.Exec(ctx, `WITH tick AS (UPDATE purge_generation_state SET generation = $1::bigint + 1
			WHERE id = true AND generation < $1::bigint RETURNING generation)
		INSERT INTO purge_generations (tag, generation) SELECT $2, generation FROM tick
		ON CONFLICT (tag) DO UPDATE SET generation = GREATEST(purge_generations.generation, excluded.generation)`,
		int64(seen), tag); err != nil { //nolint:gosec // generations come from a bigint column
		return fmt.Errorf("raise purge generation: %w", err)
	}
	return nil
}

// RecordPurge records tag as purged at the current durable purge generation
// and returns that generation, without allocating a new one.
func RecordPurge(ctx context.Context, pool *pgxpool.Pool, tag string) (uint64, error) {
	var generation int64
	if err := pool.QueryRow(ctx, `INSERT INTO purge_generations (tag, generation)
		SELECT $1, generation FROM purge_generation_state WHERE id = true
		ON CONFLICT (tag) DO UPDATE SET generation = GREATEST(purge_generations.generation, excluded.generation)
		RETURNING generation`, tag).Scan(&generation); err != nil {
		return 0, fmt.Errorf("record purge of %s: %w", tag, err)
	}
	return uint64(generation), nil
}

// Trigger queues a publish now without naming a change, for the initial static build.
func (n *Notifier) Trigger(ctx context.Context) error {
	_, err := n.client.Insert(ctx, StaticDeployArgs{Reason: "manual"}, nil)
	return err
}

// hostConnectionTx returns the stored publishing connection that a publish by
// hand queued in tx is for, or nil when there is none.
func (n *Notifier) hostConnectionTx(ctx context.Context, tx pgx.Tx) (*uuid.UUID, error) {
	if n.settings.HostFromEnvironment {
		return nil, nil
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM host_connections`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the publishing connection: %w", err)
	}
	return &id, nil
}

// TriggerTx records a manual publish and queues it in the same transaction. The
// publish reaches only the publishing connection that exists now.
func (n *Notifier) TriggerTx(ctx context.Context, tx pgx.Tx, change Change) error {
	if change.Kind == "" {
		change.Kind = KindRepublish
	}
	var err error
	if change.HostConnectionID, err = n.hostConnectionTx(ctx, tx); err != nil {
		return err
	}
	if err := RecordChangeTx(ctx, tx, change); err != nil {
		return err
	}
	inserted, err := n.client.InsertTx(ctx, tx, StaticDeployArgs{Reason: "manual"}, nil)
	if err != nil {
		return err
	}
	// A manual request must not wait for a host's automatic rate-limit retry.
	if inserted.Job.State == rivertype.JobStateScheduled {
		_, err = n.client.JobRetryTx(ctx, tx, inserted.Job.ID)
	}
	return err
}

// ErrRetryQueued refuses a retry while another retry of the same run has not
// finished.
var ErrRetryQueued = db.Conflict("a retry of this deploy run is already queued")

// RetryTx queues run runID again as change, a run of its own, in tx. The
// worker records it as one history row with exactly this kind, actor and
// summary. It returns ErrRetryQueued while an earlier retry of the run is
// unfinished, or while the run is itself a retry River will still attempt
// again.
func (n *Notifier) RetryTx(ctx context.Context, tx pgx.Tx, runID int64, change Change) error {
	// The row lock makes two retries of one run take turns.
	var jobID *int64
	if err := tx.QueryRow(ctx, `SELECT job_id FROM deploys WHERE id = $1 FOR UPDATE`, runID).Scan(&jobID); err != nil {
		return fmt.Errorf("lock deploy run %d for a retry: %w", runID, err)
	}
	var queued bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM river_job
		WHERE kind = $1 AND state NOT IN ('completed', 'cancelled', 'discarded')
		AND ((args->'retry'->>'of')::bigint = $2 OR (id = $3 AND args->'retry' IS NOT NULL)))`,
		StaticDeployArgs{}.Kind(), runID, jobID).Scan(&queued); err != nil {
		return fmt.Errorf("check queued retries of deploy run %d: %w", runID, err)
	}
	if queued {
		return ErrRetryQueued
	}
	connectionID, err := n.hostConnectionTx(ctx, tx)
	if err != nil {
		return err
	}
	retry := &RetryRun{ID: uuid.New(), Of: runID, Kind: change.Kind, ActorID: change.ActorID, Summary: change.Summary, ImpersonatorID: change.ImpersonatorID, HostConnectionID: connectionID}
	_, err = n.client.InsertTx(ctx, tx, StaticDeployArgs{Reason: "manual", Retry: retry}, nil)
	return err
}

type Worker struct {
	river.WorkerDefaults[StaticDeployArgs]
	pool       *pgxpool.Pool
	settings   Settings
	publishers []Publisher
	modelHash  string
	// drainHook runs inside the drain transaction in tests.
	drainHook func(context.Context, pgx.Tx) error
	// retryStartedHook runs after a retry's row commits, to stop the worker there in tests.
	retryStartedHook func(context.Context, int64) error
	metrics          *metrics.Instruments
}

func (w *Worker) WithMetrics(instruments *metrics.Instruments) *Worker {
	w.metrics = instruments
	return w
}

func NewWorker(pool *pgxpool.Pool, s Settings, publishers ...Publisher) *Worker {
	return &Worker{pool: pool, settings: s, publishers: publishers}
}

// WithModel names the content model this server runs. A static build reads this
// server's API, so during a rolling deployment an older server leaves the build
// to one that runs the recorded model.
func (w *Worker) WithModel(hash string) *Worker {
	w.modelHash = hash
	return w
}

var (
	errOtherModel  = errors.New("the site is published under another content model")
	errModeChanged = errors.New("the render mode changed as the publish started")
)

// checkModelTx returns errOtherModel when a static build is due and the site is
// published under a model this server does not run. startRun calls it with the
// pending work locked, so a newer server's publication is either seen here or
// stays pending for the next run.
func (w *Worker) checkModelTx(ctx context.Context, tx pgx.Tx, buildsStatic bool) error {
	if !buildsStatic || w.modelHash == "" {
		return nil
	}
	var other bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM published_content_model WHERE hash <> $1)`, w.modelHash).Scan(&other); err != nil {
		return err
	}
	if other {
		return errOtherModel
	}
	return nil
}

// Timeout overrides River's one-minute job default when a static build runs:
// the job may wait for another instance's build to release the lock, then run its own.
func (w *Worker) Timeout(*river.Job[StaticDeployArgs]) time.Duration {
	var build, upload time.Duration
	for _, p := range w.publishers {
		if sp, ok := p.(*StaticPublisher); ok {
			build = max(build, sp.buildTimeout())
		}
		if pp, ok := p.(*PagesPublisher); ok {
			upload = max(upload, pp.uploadTimeout())
		}
	}
	if build == 0 {
		return 0
	}
	return 2*build + time.Minute + upload
}

func (w *Worker) Work(ctx context.Context, job *river.Job[StaticDeployArgs]) error {
	mode, buildsStatic := w.readStaticMode(ctx, w.pool)
	if buildsStatic {
		lock, err := db.LockSession(ctx, w.pool, staticBuildLockKey)
		if err != nil {
			return fmt.Errorf("static build lock: %w", err)
		}
		defer db.CloseSession(lock)
	}
	run, err := w.startRun(ctx, job, buildsStatic)
	if errors.Is(err, errOtherModel) {
		slog.InfoContext(ctx, "deploy left to a server with the published content model", "event", "deploy.other_model")
		return river.JobSnooze(max(w.settings.Debounce, 10*time.Second))
	}
	if errors.Is(err, errModeChanged) {
		return river.JobSnooze(time.Second)
	}
	if err != nil {
		return err
	}
	changedAt := run.changedAt
	if changedAt.IsZero() {
		changedAt = time.Now()
	}
	tags := append([]string{}, job.Args.Tags...)
	for _, tag := range run.tags {
		tags = append(tags, tag.Tag)
	}
	report := &runReport{}
	pagesConfigured := false
	pagesProject := ""
	pagesSiteURL := ""
	for _, publisher := range w.publishers {
		if pages, ok := publisher.(*PagesPublisher); ok {
			pagesConfigured = true
			pagesProject = pages.Project
			pagesSiteURL = pages.SiteURL
			break
		}
	}
	event := PublishEvent{
		Reason: job.Args.Reason, Tags: uniqueTags(tags), ChangedAt: changedAt, AddressPurge: run.addressPurge,
		ActorID: run.actorID, Summary: run.summary, HostConnectionID: run.hostConnectionID, static: mode, buildLocked: buildsStatic, report: report,
		runID: run.id, pagesConfigured: pagesConfigured, pagesProject: pagesProject, pagesSiteURL: pagesSiteURL,
	}
	if job.Args.Retry != nil {
		event.retryOf = job.Args.Retry.Of
	}
	if job.JobRow != nil {
		event.jobID = job.ID
	}
	if n := len(run.changes); n != 0 {
		event.lastChange = run.changes[n-1].id
	}
	notifyDeploy(ctx, w.pool, run.id, "running")

	errs := w.publish(ctx, event)
	publishErr := errors.Join(errs...)
	run.connectionGone = len(errs) == 1 && errors.Is(errs[0], ErrHostConnectionChanged)
	// The job context may have expired with the build; the outcome is still recorded.
	if err := w.finishRun(context.WithoutCancel(ctx), run, publishErr, report); err != nil {
		return errors.Join(publishErr, err)
	}
	status := "succeeded"
	if publishErr != nil {
		status = "failed"
	}
	w.metrics.Publish(ctx, status)
	notifyDeploy(context.WithoutCancel(ctx), w.pool, run.id, status)
	if publishErr != nil {
		slog.ErrorContext(ctx, "deploy failed", "event", "deploy.failed", "deploy_id", run.id, "err", publishErr)
		var limited *NetlifyRateLimit
		if errors.As(publishErr, &limited) {
			return river.JobSnooze(limited.After)
		}
		if !run.connectionGone {
			return publishErr
		}
	} else {
		slog.InfoContext(ctx, "deploy succeeded", "event", "deploy.succeeded", "deploy_id", run.id)
	}
	if job.Args.Retry != nil {
		// Pending work runs in a job of its own; snoozing would run the retry
		// twice. The retry is over, so a failure here must not fail it.
		if err := w.queuePending(ctx); err != nil {
			slog.ErrorContext(ctx, "queue pending publish work after a retry", "event", "deploy.pending_queue_failed", "deploy_id", run.id, "err", err)
		}
		return nil
	}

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

// queuePending queues an ordinary publish for work that is still pending.
// While the job that recorded the work is alive the insert folds into it; when
// that job has used up its attempts, nothing else would publish the work until
// the next change.
func (w *Worker) queuePending(ctx context.Context) error {
	pending, err := pendingWork(ctx, w.pool)
	if err != nil || !pending {
		return err
	}
	rows, err := w.pool.Query(ctx, `SELECT tag FROM pending_publish_tags`)
	if err != nil {
		return err
	}
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	_, err = client.Insert(ctx, StaticDeployArgs{Reason: "content_changed", AddressPurge: pathTagsOnly(tags)},
		&river.InsertOpts{ScheduledAt: time.Now().Add(w.settings.Debounce)})
	return err
}

func notifyDeploy(ctx context.Context, pool *pgxpool.Pool, id int64, status string) {
	// Live UI hint; River must not retry a recorded deploy transition on a notify error.
	_ = adminevents.Publish(ctx, pool, adminevents.Event{
		Type:   adminevents.TypeJobChanged,
		Kind:   adminevents.JobDeploy,
		JobID:  strconv.FormatInt(id, 10),
		Status: status,
	})
}

// startedRun is a deploy run recorded as running, with the pending work it
// drained or recovered from an interrupted attempt.
type startedRun struct {
	id             int64
	tags           []payloadTag
	changedAt      time.Time
	changes        []pendingChange
	actorID        *uuid.UUID
	impersonatorID *uuid.UUID
	summary        string
	addressPurge   bool
	// hostConnectionID is PublishEvent.HostConnectionID.
	hostConnectionID *uuid.UUID
	// connectionGone says that all that failed was a publish by hand whose
	// connection no longer exists. No other attempt can help it, so the run
	// stays failed and puts no work back: the next upload holds the whole site.
	connectionGone bool
}

// payloadTag is one drained tag with the values a retry restores.
type payloadTag struct {
	Tag       string    `json:"tag"`
	ChangedAt time.Time `json:"changed_at"`
	Since     time.Time `json:"since"`
}

// pendingChange is a drained Change with the order and time it was written with.
type pendingChange struct {
	Change
	id int64
	at time.Time
}

// runPayload is the pending work a running deploy row holds, so an attempt
// that dies mid-run loses none of it.
type runPayload struct {
	Tags         []payloadTag    `json:"tags"`
	Changes      []payloadChange `json:"changes"`
	ActorID      *uuid.UUID      `json:"actor_id,omitempty"`
	AddressPurge bool            `json:"address_purge"`
	EntryIDs     []uuid.UUID     `json:"entry_ids,omitempty"`
}

func entryIDsFromPayloadTags(tags []payloadTag) []uuid.UUID {
	set := map[uuid.UUID]bool{}
	for _, tag := range tags {
		if !strings.HasPrefix(tag.Tag, "entry:") {
			continue
		}
		id, err := uuid.Parse(strings.TrimPrefix(tag.Tag, "entry:"))
		if err == nil {
			set[id] = true
		}
	}
	ids := make([]uuid.UUID, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}

// finishedRunPayload keeps only the entry ids of a settled run and, when it
// skipped the upload to the host, the updates that still wait for one. Other
// drained work must not stay in the history: a failure has put it back, and a
// success does not need it again.
func finishedRunPayload(tags []payloadTag, changes []pendingChange, uploadSkipped bool) (any, error) {
	ids := entryIDsFromPayloadTags(tags)
	if len(ids) == 0 && !uploadSkipped {
		return nil, nil
	}
	kept := struct {
		EntryIDs      []uuid.UUID     `json:"entry_ids,omitempty"`
		ChangesCount  *int            `json:"changes_count,omitempty"`
		Held          []payloadChange `json:"held,omitempty"`
		UploadSkipped bool            `json:"upload_skipped,omitempty"`
	}{EntryIDs: ids, UploadSkipped: uploadSkipped}
	if uploadSkipped {
		for _, c := range changes {
			if CountsAsUpdate(c.Kind) {
				kept.Held = append(kept.Held, newPayloadChange(c))
			}
		}
		count := len(kept.Held)
		kept.ChangesCount = &count
	}
	payload, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

type payloadChange struct {
	ID               int64      `json:"id"`
	Kind             string     `json:"kind"`
	ActorID          *uuid.UUID `json:"actor_id"`
	EntryID          *uuid.UUID `json:"entry_id,omitempty"`
	ImpersonatorID   *uuid.UUID `json:"impersonator_id,omitempty"`
	Summary          string     `json:"summary"`
	At               time.Time  `json:"at"`
	HostConnectionID *uuid.UUID `json:"host_connection_id,omitempty"`
}

// interruptedReason is the failure_reason of a run whose worker stopped
// before recording an outcome.
const interruptedReason = "The run stopped before it finished; a later run took over its changes."

// pendingLockTimeout bounds how long the worker waits for a pending-work or
// actor lock, so a slow writer fails the attempt for River to retry instead of
// stalling the worker. Tests shorten it.
var pendingLockTimeout = 10 * time.Second

func setLockTimeoutTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, pendingLockTimeout.String())
	return err
}

// lockPendingTx locks the pending work against writes until tx ends, so no
// write lands between draining one table and the other. Every transaction
// that touches both takes the locks in one order: purge_generation_state,
// pending_publish_tags, then pending_publish_changes. A writer takes the
// generation row before its tag rows; a restore does not allocate another
// generation, so it never takes the locks in reverse.
func lockPendingTx(ctx context.Context, tx pgx.Tx) error {
	if err := setLockTimeoutTx(ctx, tx); err != nil {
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
// as running with what it drained. The actor is
// credited after that transaction because pending_publish_changes has no user
// foreign key: the drain never waits on a user row while holding pending rows.
func (w *Worker) startRun(ctx context.Context, job *river.Job[StaticDeployArgs], buildsStatic bool) (startedRun, error) {
	r := startedRun{addressPurge: job.Args.AddressPurge}
	var jobID *int64
	if job.JobRow != nil {
		jobID = &job.ID
	}
	if job.Args.Retry != nil {
		return w.startRetryRun(ctx, job.Args.Retry, jobID, buildsStatic)
	}
	var interrupted []int64
	err := pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := lockPendingTx(ctx, tx); err != nil {
			return err
		}
		// A switch saved since Work read the mode has its change in the pending
		// work. A run in the old mode would collect it and build nothing.
		// The read uses tx: saves that wait for the lock can hold the rest of the pool.
		if mode, builds := w.readStaticMode(ctx, tx); mode != nil && mode.err != nil {
			return fmt.Errorf("read render mode: %w", mode.err)
		} else if builds != buildsStatic {
			return errModeChanged
		}
		if err := w.checkModelTx(ctx, tx, buildsStatic); err != nil {
			return err
		}
		recovered, ids, err := recoverInterruptedTx(ctx, tx, jobID)
		if err != nil {
			return err
		}
		interrupted = ids
		drainedTags, err := drainPendingTagsTx(ctx, tx)
		if err != nil {
			return err
		}
		drainedChanges, err := drainPendingChangesTx(ctx, tx)
		if err != nil {
			return err
		}

		var recoveredTags []payloadTag
		var recoveredChanges []pendingChange
		for _, payload := range recovered {
			r.addressPurge = r.addressPurge && payload.AddressPurge
			recoveredTags = append(recoveredTags, payload.Tags...)
			for _, c := range payload.Changes {
				recoveredChanges = append(recoveredChanges, pendingChange{
					Change: Change{Kind: c.Kind, ActorID: c.ActorID, Summary: c.Summary, ImpersonatorID: c.ImpersonatorID, HostConnectionID: c.HostConnectionID, EntryID: c.EntryID},
					id:     c.ID,
					at:     c.At,
				})
			}
		}
		r.tags = mergePayloadTags(recoveredTags, drainedTags)
		r.changes = append(recoveredChanges, drainedChanges...)
		sort.Slice(r.changes, func(i, j int) bool { return r.changes[i].id < r.changes[j].id })
		for _, c := range r.changes {
			if c.HostConnectionID != nil {
				r.hostConnectionID = c.HostConnectionID
			}
		}
		// An address purge uploads nothing, so one that took a publish by hand
		// with it runs as that publish.
		r.addressPurge = r.addressPurge && r.hostConnectionID == nil
		for _, tag := range r.tags {
			if tag.ChangedAt.After(r.changedAt) {
				r.changedAt = tag.ChangedAt
			}
		}
		if payloadTagsOnly(r.addressPurge, r.tags) {
			buildsStatic = false
		}
		desc := describeRun(job.Args.Reason, r.changes, r.tags)
		// A run before this one can have taken the purge's work. Recorded as a
		// publish, it would count as the upload that held updates wait for.
		if len(r.changes) == 0 && payloadTagsOnly(r.addressPurge, r.tags) {
			desc = Change{Kind: KindCachePurge, Summary: "Purged single addresses"}
		}
		r.actorID = desc.ActorID
		r.impersonatorID = desc.ImpersonatorID
		r.summary = desc.Summary
		payload, err := json.Marshal(newRunPayload(r))
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO deploys (status, static_build, kind, summary, job_id, payload, impersonator_id)
			VALUES ('running', $1, $2, $3, $4, $5, $6) RETURNING id`,
			buildsStatic, desc.Kind, desc.Summary, jobID, payload, desc.ImpersonatorID).Scan(&r.id); err != nil {
			return err
		}
		if w.drainHook != nil {
			return w.drainHook(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return startedRun{}, fmt.Errorf("start deploy run: %w", err)
	}
	for _, id := range interrupted {
		notifyDeploy(ctx, w.pool, id, "failed")
	}
	if r.actorID != nil {
		if err := creditRunActor(ctx, w.pool, r.id, *r.actorID); err != nil {
			return startedRun{}, fmt.Errorf("credit deploy actor: %w", err)
		}
	}
	return r, nil
}

// startRetryRun records a retried run as running without draining pending
// work, which stays with the jobs that queued it. The payload lets a later run
// mark this one failed if its worker dies; it holds no work to take over.
func (w *Worker) startRetryRun(ctx context.Context, retry *RetryRun, jobID *int64, buildsStatic bool) (startedRun, error) {
	r := startedRun{actorID: retry.ActorID, impersonatorID: retry.ImpersonatorID, summary: retry.Summary, hostConnectionID: retry.HostConnectionID}
	payload, err := json.Marshal(newRunPayload(r))
	if err != nil {
		return startedRun{}, fmt.Errorf("start retried deploy run: %w", err)
	}
	var interrupted []int64
	err = pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := w.checkModelTx(ctx, tx, buildsStatic); err != nil {
			return err
		}
		// The caller is written with the row, after locking the user the way
		// creditRunActor does, so no stop can leave the row without it. The user
		// is locked before any deploy row, the order DeleteUser takes them in.
		var actor *uuid.UUID
		if retry.ActorID != nil {
			if err := setLockTimeoutTx(ctx, tx); err != nil {
				return err
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR KEY SHARE`, *retry.ActorID).Scan(&id)
			switch {
			case err == nil:
				actor = &id
			case !errors.Is(err, pgx.ErrNoRows):
				return err
			}
		}
		if jobID != nil {
			rows, err := tx.Query(ctx, `UPDATE deploys SET status = 'failed', detail = $1, finished_at = now(), failure_reason = $1, payload = NULL
				WHERE job_id = $2 AND status = 'running' RETURNING id`, interruptedReason, *jobID)
			if err != nil {
				return err
			}
			if interrupted, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, `INSERT INTO deploys (status, static_build, kind, summary, job_id, payload, actor_id, impersonator_id)
			VALUES ('running', $1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			buildsStatic, retry.Kind, retry.Summary, jobID, payload, actor, retry.ImpersonatorID).Scan(&r.id)
	})
	if err != nil {
		return startedRun{}, fmt.Errorf("start retried deploy run: %w", err)
	}
	for _, id := range interrupted {
		notifyDeploy(ctx, w.pool, id, "failed")
	}
	if w.retryStartedHook != nil {
		if err := w.retryStartedHook(ctx, r.id); err != nil {
			return startedRun{}, err
		}
	}
	return r, nil
}

func newPayloadChange(c pendingChange) payloadChange {
	return payloadChange{
		ID: c.id, Kind: c.Kind, ActorID: c.ActorID, EntryID: c.EntryID, ImpersonatorID: c.ImpersonatorID, Summary: c.Summary, At: c.at, HostConnectionID: c.HostConnectionID,
	}
}

func newRunPayload(r startedRun) runPayload {
	p := runPayload{Tags: append([]payloadTag(nil), r.tags...), Changes: []payloadChange{}, ActorID: r.actorID, AddressPurge: r.addressPurge, EntryIDs: entryIDsFromPayloadTags(r.tags)}
	for _, c := range r.changes {
		p.Changes = append(p.Changes, newPayloadChange(c))
	}
	return p
}

// creditRunActor copies the actor into the run's user foreign key while the
// user still exists. It locks the user before the deploy row, the same order
// as DeleteUser, so a concurrent delete cannot deadlock it.
func creditRunActor(ctx context.Context, pool *pgxpool.Pool, runID int64, actor uuid.UUID) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := setLockTimeoutTx(ctx, tx); err != nil {
			return err
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id = $1 FOR KEY SHARE`, actor).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE deploys SET actor_id = $2 WHERE id = $1 AND status = 'running'`, runID, actor)
		return err
	})
}

// recoverInterruptedTx marks every interrupted run failed and returns the work
// their payloads held and their ids. A run counts as interrupted when its River job is no longer
// running, or when it belongs to this job's earlier attempt.
//
// The failed row keeps its attribution. A worker that stopped after startRun
// committed but before creditRunActor left actor_id null, so it is credited
// from the payload's actor while that user still exists.
func recoverInterruptedTx(ctx context.Context, tx pgx.Tx, jobID *int64) ([]runPayload, []int64, error) {
	rows, err := tx.Query(ctx, `UPDATE deploys SET status = 'failed', detail = $1, finished_at = now(), failure_reason = $1, payload = NULL,
			actor_id = COALESCE(deploys.actor_id, (SELECT u.id FROM users u
				WHERE u.id = NULLIF(old.payload->>'actor_id', '')::uuid FOR KEY SHARE OF u))
		FROM (SELECT id, payload FROM deploys
			WHERE status = 'running' AND payload IS NOT NULL AND kind <> 'hook'
			AND (($2::bigint IS NOT NULL AND job_id = $2) OR NOT EXISTS (
				SELECT 1 FROM river_job j WHERE j.id = deploys.job_id AND j.state = 'running'))
			FOR UPDATE) old
		WHERE deploys.id = old.id
		RETURNING old.id, old.payload`, interruptedReason, jobID)
	if err != nil {
		return nil, nil, fmt.Errorf("recover interrupted deploys: %w", err)
	}
	var ids []int64
	payloads, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (runPayload, error) {
		var id int64
		var payload runPayload
		err := row.Scan(&id, &payload)
		ids = append(ids, id)
		return payload, err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("recover interrupted deploys: %w", err)
	}
	for i, payload := range payloads {
		kept, err := finishedRunPayload(payload.Tags, nil, false)
		if err != nil {
			return nil, nil, err
		}
		if kept == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE deploys SET payload = $2 WHERE id = $1`, ids[i], kept); err != nil {
			return nil, nil, fmt.Errorf("keep interrupted deploy entries: %w", err)
		}
	}
	return payloads, ids, nil
}

// drainPendingTagsTx takes every pending tag. lockPendingTx holds the table
// against concurrent writes, so the delete is the whole visible batch.
func drainPendingTagsTx(ctx context.Context, tx pgx.Tx) ([]payloadTag, error) {
	rows, err := tx.Query(ctx, `DELETE FROM pending_publish_tags RETURNING tag, changed_at, pending_since`)
	if err != nil {
		return nil, fmt.Errorf("drain pending tags: %w", err)
	}
	tags, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (payloadTag, error) {
		var tag payloadTag
		err := row.Scan(&tag.Tag, &tag.ChangedAt, &tag.Since)
		return tag, err
	})
	if err != nil {
		return nil, fmt.Errorf("drain pending tags: %w", err)
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i].Tag < tags[j].Tag })
	return tags, nil
}

// drainPendingChangesTx takes every pending change in the order it was written.
func drainPendingChangesTx(ctx context.Context, tx pgx.Tx) ([]pendingChange, error) {
	rows, err := tx.Query(ctx, `DELETE FROM pending_publish_changes RETURNING id, kind, actor_id, summary, created_at, impersonator_id, host_connection_id, entry_id`)
	if err != nil {
		return nil, fmt.Errorf("drain publish changes: %w", err)
	}
	changes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingChange, error) {
		var c pendingChange
		err := row.Scan(&c.id, &c.Kind, &c.ActorID, &c.Summary, &c.at, &c.ImpersonatorID, &c.HostConnectionID, &c.EntryID)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("drain publish changes: %w", err)
	}
	// DELETE ... RETURNING has no ORDER BY.
	sort.Slice(changes, func(i, j int) bool { return changes[i].id < changes[j].id })
	return changes, nil
}

func mergePayloadTags(groups ...[]payloadTag) []payloadTag {
	byTag := map[string]payloadTag{}
	for _, group := range groups {
		for _, tag := range group {
			cur, ok := byTag[tag.Tag]
			if !ok {
				byTag[tag.Tag] = tag
				continue
			}
			if tag.ChangedAt.After(cur.ChangedAt) {
				cur.ChangedAt = tag.ChangedAt
			}
			if tag.Since.Before(cur.Since) {
				cur.Since = tag.Since
			}
			byTag[tag.Tag] = cur
		}
	}
	out := make([]payloadTag, 0, len(byTag))
	for _, tag := range byTag {
		out = append(out, tag)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tag < out[j].Tag })
	return out
}

func payloadTagsOnly(addressPurge bool, tags []payloadTag) bool {
	if !addressPurge {
		return false
	}
	for _, tag := range tags {
		if !strings.HasPrefix(tag.Tag, PathTagPrefix) {
			return false
		}
	}
	return true
}

// CountsAsUpdate reports whether a change of this kind changed the site's
// content. KindTagsOnly and KindRepurge are markers for the worker, and
// KindRepublish asks for a publish.
func CountsAsUpdate(kind string) bool {
	return kind != KindTagsOnly && kind != KindRepurge && kind != KindRepublish
}

// describeRun picks a run's kind, actor and summary from its changes. The
// newest change names them; an unnamed newest change becomes a count because
// writes that cannot name themselves yet still count once each. KindRepurge
// and KindTagsOnly markers are left out; a run of KindRepurge markers alone is
// a cache purge, but one that also drained a KindTagsOnly write has tags no
// earlier run lists, so it stays a retryable publish.
func describeRun(reason string, changes []pendingChange, tags []payloadTag) Change {
	counted := make([]pendingChange, 0, len(changes))
	tagsOnly := false
	for _, c := range changes {
		switch c.Kind {
		case KindRepurge:
		case KindTagsOnly:
			tagsOnly = true
		default:
			counted = append(counted, c)
		}
	}
	if len(counted) == 0 && len(changes) != 0 && !tagsOnly && reason != "manual" {
		if len(tags) != 0 && payloadTagsOnly(true, tags) {
			return Change{Kind: KindCachePurge, Summary: "Purged single addresses"}
		}
		return Change{Kind: KindCachePurge, Summary: "Purged cached pages again"}
	}
	changes = counted
	if len(changes) == 0 {
		if reason == "manual" {
			return Change{Kind: KindRepublish, Summary: "Republished the site"}
		}
		if len(tags) != 0 {
			return Change{Kind: KindPublish, Summary: countSummary(1)}
		}
		return Change{Kind: KindPublish, Summary: countSummary(0)}
	}
	newest := changes[len(changes)-1]
	kind := newest.Kind
	if kind == "" {
		kind = KindPublish
	}
	run := Change{Kind: kind, ActorID: newest.ActorID, ImpersonatorID: newest.ImpersonatorID, Summary: newest.Summary}
	if run.Summary == "" {
		run.Summary = countSummary(len(changes))
		return run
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

func countSummary(n int) string {
	if n == 1 {
		return "1 change"
	}
	return fmt.Sprintf("%d changes", n)
}

// finishRun records the run's outcome. A failed run that River tries again puts
// its drained work back in the same transaction: tags written by newer
// publishes already exist and are kept.
func (w *Worker) finishRun(ctx context.Context, r startedRun, publishErr error, report *runReport) error {
	status, detail, reason, page := "succeeded", "", "", ""
	if publishErr != nil {
		reason, page = failureOf(publishErr)
		status, detail = "failed", reason
	}
	return pgx.BeginFunc(ctx, w.pool, func(tx pgx.Tx) error {
		if err := setLockTimeoutTx(ctx, tx); err != nil {
			return fmt.Errorf("finish deploy run: %w", err)
		}
		if publishErr != nil && !r.connectionGone {
			if err := lockPendingTx(ctx, tx); err != nil {
				return err
			}
			tags := r.tags
			if !r.addressPurge && payloadTagsOnly(true, tags) {
				now := time.Now()
				tags = append(append([]payloadTag(nil), tags...), payloadTag{Tag: "site", ChangedAt: now, Since: now})
			}
			if err := restoreTagsTx(ctx, tx, tags); err != nil {
				return fmt.Errorf("restore drained tags: %w", err)
			}
			if err := restoreChangesTx(ctx, tx, r.changes); err != nil {
				return fmt.Errorf("restore publish changes: %w", err)
			}
		}
		payload, err := finishedRunPayload(r.tags, r.changes, report.uploadSkipped)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE deploys SET status = $2, detail = $3, finished_at = now(),
			pages_total = $4, pages_done = $5, failure_reason = $6, failed_page = $7, payload = $8 WHERE id = $1`,
			r.id, status, detail, report.pagesTotal, report.pagesDone, reason, page, payload)
		if err != nil {
			return fmt.Errorf("record deploy %d: %w", r.id, err)
		}
		// A locked row is left for the next upload: deleting a user locks their
		// earlier runs first, and waiting for it could undo this record.
		if _, err := tx.Exec(ctx, `UPDATE deploys SET payload = payload - 'held'
			WHERE id IN (SELECT id FROM deploys WHERE id < $1 AND payload ? 'held' FOR UPDATE SKIP LOCKED)
			AND EXISTS (SELECT 1 FROM deploys finished WHERE finished.id = $1 AND finished.status = 'succeeded'
				AND finished.kind IN ('unknown', 'publish', 'republish')
				AND NOT COALESCE((finished.payload->>'upload_skipped')::boolean, false))`, r.id); err != nil {
			return fmt.Errorf("clear held deploy changes before %d: %w", r.id, err)
		}
		return nil
	})
}

// restoreTagsTx puts a drained batch back after a failed publish. It does not
// allocate another purge generation: the original writes already did. Existing
// rows keep the newer write's changed_at and the oldest pending_since.
func restoreTagsTx(ctx context.Context, tx pgx.Tx, tags []payloadTag) error {
	for _, tag := range tags {
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_tags (tag, changed_at, pending_since)
			VALUES ($1, $2, $3)
			ON CONFLICT (tag) DO UPDATE SET
				changed_at = GREATEST(pending_publish_tags.changed_at, excluded.changed_at),
				pending_since = LEAST(pending_publish_tags.pending_since, excluded.pending_since)`,
			tag.Tag, tag.ChangedAt, tag.Since); err != nil {
			return err
		}
	}
	return nil
}

// restoreChangesTx puts drained changes back with their original order and
// write times. An actor deleted since the drain comes back as NULL: the
// pending table has no user foreign key to enforce that itself.
func restoreChangesTx(ctx context.Context, tx pgx.Tx, changes []pendingChange) error {
	for _, c := range changes {
		actorID := c.ActorID
		if actorID != nil {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, *actorID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				actorID = nil
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pending_publish_changes (id, kind, actor_id, summary, created_at, impersonator_id, host_connection_id, entry_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, c.id, c.Kind, actorID, c.Summary, c.at, c.ImpersonatorID, c.HostConnectionID, c.EntryID); err != nil {
			return err
		}
	}
	return nil
}

func pendingWork(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var count int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pending_publish_tags) + (SELECT count(*) FROM pending_publish_changes)`).Scan(&count); err != nil {
		return false, err
	}
	return count != 0, nil
}

// readStaticMode reads the render mode through q and reports whether a
// run builds the static site: a static publisher is configured and the site is
// in static mode. The mode is nil when no static publisher reads one. A failed
// read counts as no build; the static publisher then fails the deploy itself.
func (w *Worker) readStaticMode(ctx context.Context, q RowQuerier) (*staticMode, bool) {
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
			active, err := sp.Active(ctx, q)
			mode = &staticMode{active: active, err: err}
		}
		if mode.err == nil && mode.active {
			builds = true
		}
	}
	return mode, builds
}

// publish runs every publisher and returns the errors of those that failed.
func (w *Worker) publish(ctx context.Context, event PublishEvent) []error {
	var errs []error
	for _, publisher := range w.publishers {
		if err := publisher.Publish(ctx, event); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// drainPendingTags atomically takes every currently pending tag. Each row can
// be returned by only one transaction, even if workers race. It returns the
// tags, the newest change among them and each tag's pending_since.
func drainPendingTags(ctx context.Context, pool *pgxpool.Pool) ([]string, time.Time, map[string]time.Time, error) {
	var drained []payloadTag
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := setLockTimeoutTx(ctx, tx); err != nil {
			return err
		}
		var err error
		drained, err = drainPendingTagsTx(ctx, tx)
		return err
	})
	if err != nil {
		return nil, time.Time{}, nil, err
	}
	tags := make([]string, 0, len(drained))
	since := map[string]time.Time{}
	var latest time.Time
	for _, tag := range drained {
		tags = append(tags, tag.Tag)
		since[tag.Tag] = tag.Since
		if tag.ChangedAt.After(latest) {
			latest = tag.ChangedAt
		}
	}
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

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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/botauth"
	"gocms/api/internal/db"
	"gocms/api/internal/logging"
	"gocms/api/internal/metrics"
)

const (
	// HookRunsPublish calls a hook when the deploy pipeline publishes content.
	HookRunsPublish = "publish"
	// HookRunsManual leaves a hook enabled but calls it only from its Run action.
	HookRunsManual = "manual"
)

// ValidationError is safe to show to API callers. Field names the input field
// the message belongs to, or is empty when no single field is known.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

var (
	// ErrHookNotFound is returned for a name missing from the server configuration.
	ErrHookNotFound = db.NotFound("deploy hook not found")
	// ErrHookDisabled refuses a manual run of a hook turned off in the admin.
	ErrHookDisabled = db.Conflict("deploy hook is disabled")
)

// HookConfig is one deploy hook read from the server's environment. URL never
// leaves the process except in the POST to the hook itself.
type HookConfig struct {
	Name string
	URL  logging.Secret
}

// Hook is the admin view of a configured hook. URL is masked.
type Hook struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
	Runs    string `json:"runs"`
	LastRun *Run   `json:"last_run"`
}

// HookInput is a PATCH to a hook's settings. Nil fields keep their values.
type HookInput struct {
	Enabled *bool   `json:"enabled"`
	Runs    *string `json:"runs"`
}

type hookSettings struct {
	enabled bool
	runs    string
}

// HookStore joins the configured hooks to their settings in PostgreSQL and
// queues their deliveries. It never writes a hook URL to PostgreSQL.
type HookStore struct {
	pool   *pgxpool.Pool
	client *river.Client[pgx.Tx]
	hooks  map[string]HookConfig
	order  []string
}

func NewHookStore(pool *pgxpool.Pool, client *river.Client[pgx.Tx], configs []HookConfig) *HookStore {
	s := &HookStore{pool: pool, client: client, hooks: make(map[string]HookConfig, len(configs))}
	for _, hook := range configs {
		s.hooks[hook.Name] = hook
		s.order = append(s.order, hook.Name)
	}
	return s
}

// List returns every configured hook in configuration order, with defaults for
// a setting row nobody has written yet.
func (s *HookStore) List(ctx context.Context) ([]Hook, error) {
	out := make([]Hook, 0, len(s.order))
	if len(s.order) == 0 {
		return out, nil
	}
	settings, err := s.readSettings(ctx, s.order)
	if err != nil {
		return nil, err
	}
	last, err := s.lastRuns(ctx, s.order)
	if err != nil {
		return nil, err
	}
	for _, name := range s.order {
		state := hookSettings{enabled: true, runs: HookRunsPublish}
		if row, ok := settings[name]; ok {
			state = row
		}
		hook := Hook{Name: name, URL: maskHookURL(string(s.hooks[name].URL)), Enabled: state.enabled, Runs: state.runs}
		if run, ok := last[name]; ok {
			runCopy := run
			hook.LastRun = &runCopy
		}
		out = append(out, hook)
	}
	return out, nil
}

// Update stores a configured hook's settings and returns its new state.
func (s *HookStore) Update(ctx context.Context, name string, in HookInput) (Hook, error) {
	if !s.configured(name) {
		return Hook{}, ErrHookNotFound
	}
	if in.Runs != nil && *in.Runs != HookRunsPublish && *in.Runs != HookRunsManual {
		return Hook{}, ValidationError{Msg: "runs must be publish or manual", Field: "runs"}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO deploy_hook_settings (name, enabled, runs) VALUES ($1, COALESCE($2::boolean, true), COALESCE($3::text, $4))
		ON CONFLICT (name) DO UPDATE SET enabled = COALESCE($2::boolean, deploy_hook_settings.enabled),
		runs = COALESCE($3::text, deploy_hook_settings.runs)`, name, in.Enabled, in.Runs, HookRunsPublish)
	if err != nil {
		return Hook{}, fmt.Errorf("save deploy hook %s: %w", name, err)
	}
	settings, err := s.readSettings(ctx, []string{name})
	if err != nil {
		return Hook{}, err
	}
	last, err := s.lastRuns(ctx, []string{name})
	if err != nil {
		return Hook{}, err
	}
	state := settings[name]
	hook := Hook{Name: name, URL: maskHookURL(string(s.hooks[name].URL)), Enabled: state.enabled, Runs: state.runs}
	if run, ok := last[name]; ok {
		runCopy := run
		hook.LastRun = &runCopy
	}
	return hook, nil
}

// Run queues one manual delivery. A disabled hook does not run even manually;
// runs only chooses whether an enabled hook also runs on publish. A nil actorID
// records the run as the system's.
func (s *HookStore) Run(ctx context.Context, name string, actorID *uuid.UUID) error {
	if !s.configured(name) {
		return ErrHookNotFound
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Writing the default row and taking the share lock both wait for a
		// change to the setting that has not committed yet, the hook's first
		// one included, so a run is never queued for a hook being turned off.
		if _, err := tx.Exec(ctx, `INSERT INTO deploy_hook_settings (name) VALUES ($1) ON CONFLICT (name) DO NOTHING`, name); err != nil {
			return fmt.Errorf("save deploy hook %s default setting: %w", name, err)
		}
		var enabled bool
		err := tx.QueryRow(ctx, `SELECT enabled FROM deploy_hook_settings WHERE name = $1 FOR SHARE`, name).Scan(&enabled)
		if err != nil {
			return fmt.Errorf("read deploy hook %s setting: %w", name, err)
		}
		if !enabled {
			return ErrHookDisabled
		}
		return s.insertRunAndJob(ctx, tx, hookEnqueue{
			name: name, reason: "manual", changedAt: time.Now(),
			actorID: actorID, summary: ManualHookSummary(name),
		})
	})
}

// Publish queues every enabled publish hook for one content publish. Hook
// rows and jobs commit together. When another publisher failed and River runs
// the publish again, a hook that already has a delivery of the same batch is
// skipped: that delivery retries as a job of its own.
func (s *HookStore) Publish(ctx context.Context, event PublishEvent) error {
	if event.PathsOnly() || len(s.order) == 0 {
		return nil
	}
	settings, err := s.readSettings(ctx, s.order)
	if err != nil {
		return err
	}
	names := []string{}
	for _, name := range s.order {
		state := hookSettings{enabled: true, runs: HookRunsPublish}
		if row, ok := settings[name]; ok {
			state = row
		}
		if state.enabled && state.runs == HookRunsPublish {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, name := range names {
			queued, err := hookBatchQueued(ctx, tx, name, event)
			if err != nil {
				return err
			}
			if queued {
				continue
			}
			if err := s.insertRunAndJob(ctx, tx, hookEnqueue{
				name: name, reason: event.Reason, tags: event.Tags, changedAt: event.ChangedAt,
				actorID: event.ActorID, summary: event.Summary,
				publishJob: event.jobID, lastChange: event.lastChange,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// hookBatchQueued reports whether an earlier attempt of event's publish job
// queued a delivery that already covers everything the batch holds. Only a
// delivery that succeeded or can still run counts, so a publish that runs again
// calls a hook its first delivery never reached. The deploys row tells: the job
// of a hook that was turned off completes although nothing was sent.
func hookBatchQueued(ctx context.Context, tx pgx.Tx, name string, event PublishEvent) (bool, error) {
	if event.jobID == 0 {
		return false, nil
	}
	var queued bool
	// A batch without tags has no change time of its own, only the attempt's.
	// The CASE keeps the cast away from other job kinds, whose run_id is a uuid.
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deploys
		LEFT JOIN river_job ON river_job.kind = $7
			AND deploys.id = CASE WHEN river_job.kind = $7 THEN (river_job.args->>'run_id')::bigint END
		WHERE deploys.kind = $1 AND deploys.hook_name = $2
		AND (deploys.status = 'succeeded' OR (deploys.status = 'running' AND river_job.state <> 'discarded'))
		AND (deploys.payload->>'publish_job')::bigint = $3
		AND COALESCE((deploys.payload->>'last_change')::bigint, 0) >= $4
		AND ($5 OR (deploys.payload->>'changed_at')::timestamptz >= $6))`,
		KindHook, name, event.jobID, event.lastChange, len(event.Tags) == 0, event.ChangedAt, HookArgs{}.Kind()).Scan(&queued)
	if err != nil {
		return false, fmt.Errorf("check queued deploy hook %s: %w", name, err)
	}
	return queued, nil
}

func (s *HookStore) configured(name string) bool {
	_, ok := s.hooks[name]
	return ok
}

func (s *HookStore) readSettings(ctx context.Context, names []string) (map[string]hookSettings, error) {
	out := map[string]hookSettings{}
	if s.pool == nil || len(names) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT name, enabled, runs FROM deploy_hook_settings WHERE name = ANY($1)`, names)
	if err != nil {
		return nil, fmt.Errorf("read deploy hook settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var state hookSettings
		if err := rows.Scan(&name, &state.enabled, &state.runs); err != nil {
			return nil, fmt.Errorf("read deploy hook settings: %w", err)
		}
		out[name] = state
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read deploy hook settings: %w", err)
	}
	return out, nil
}

func (s *HookStore) lastRuns(ctx context.Context, names []string) (map[string]Run, error) {
	out := map[string]Run{}
	if s.pool == nil || len(names) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (deploys.hook_name) `+runColumns+runFrom+`
		WHERE deploys.hook_name <> '' AND deploys.hook_name = ANY($1) ORDER BY deploys.hook_name, deploys.id DESC`, names)
	if err != nil {
		return nil, fmt.Errorf("read deploy hook runs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("read deploy hook runs: %w", err)
		}
		out[run.HookName] = run
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read deploy hook runs: %w", err)
	}
	return out, nil
}

// ManualHookSummary is the summary of a hook run someone started by hand.
func ManualHookSummary(name string) string {
	return "Ran the " + name + " deploy hook"
}

// hookRunPayload keeps the batch identity in the run's history row, which
// outlives River's cleanup of a completed delivery job.
type hookRunPayload struct {
	PublishJob int64     `json:"publish_job"`
	LastChange int64     `json:"last_change"`
	ChangedAt  time.Time `json:"changed_at"`
}

type hookEnqueue struct {
	name      string
	reason    string
	tags      []string
	changedAt time.Time
	// actorID and summary describe the change behind the delivery for the
	// history row.
	actorID *uuid.UUID
	summary string
	// publishJob and lastChange identify the batch of an automatic delivery.
	publishJob int64
	lastChange int64
}

func (s *HookStore) insertRunAndJob(ctx context.Context, tx pgx.Tx, in hookEnqueue) error {
	if s.client == nil {
		return errors.New("deploy hook queue is not configured")
	}
	changedAt := in.changedAt
	if changedAt.IsZero() {
		changedAt = time.Now()
	}
	payload, err := json.Marshal(hookRunPayload{PublishJob: in.publishJob, LastChange: in.lastChange, ChangedAt: changedAt})
	if err != nil {
		return fmt.Errorf("record deploy hook %s batch: %w", in.name, err)
	}
	var runID int64
	err = tx.QueryRow(ctx, `INSERT INTO deploys (status, kind, hook_name, actor_id, summary, payload)
		VALUES ('running', $1, $2, (SELECT id FROM users WHERE id = $3 FOR KEY SHARE), $4, $5) RETURNING id`,
		KindHook, in.name, in.actorID, in.summary, payload).Scan(&runID)
	if err != nil {
		return fmt.Errorf("record deploy hook %s run: %w", in.name, err)
	}
	_, err = s.client.InsertTx(ctx, tx, HookArgs{
		RunID: runID, Name: in.name, Reason: in.reason, Tags: uniqueTags(in.tags), ChangedAt: changedAt,
		PublishJob: in.publishJob, LastChange: in.lastChange,
	}, nil)
	if err != nil {
		return fmt.Errorf("queue deploy hook %s run: %w", in.name, err)
	}
	return nil
}

// HookArgs carries one hook delivery. RunID ties every retry to the same
// deploys row; the URL stays in the worker's configuration and is not job data.
type HookArgs struct {
	RunID     int64     `json:"run_id"`
	Name      string    `json:"name"`
	Reason    string    `json:"reason"`
	Tags      []string  `json:"tags,omitempty"`
	ChangedAt time.Time `json:"changed_at"`
	// PublishJob is the static_deploy job that queued the delivery and
	// LastChange the newest pending change in its batch; both are zero for a
	// manual run.
	PublishJob int64 `json:"publish_job,omitempty"`
	LastChange int64 `json:"last_change,omitempty"`
}

// HookQueue is the River queue of hook deliveries. It is separate from the
// deploy queue, so a slow hook never holds up a cache purge.
const HookQueue = "deploy_hooks"

func (HookArgs) Kind() string { return "deploy_hook" }

func (HookArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: HookQueue, MaxAttempts: 3}
}

// HookWorker POSTs one configured hook. Its client has no address restrictions
// because the URL is operator configuration and local build hooks are
// supported. It never follows a redirect: the hook URL carries a credential
// that Go would otherwise forward in Referer, along with the signature headers,
// to wherever the endpoint points.
type HookWorker struct {
	river.WorkerDefaults[HookArgs]
	pool    *pgxpool.Pool
	hooks   map[string]HookConfig
	http    *http.Client
	secret  logging.Secret
	signer  *botauth.Signer
	metrics *metrics.Instruments
}

func (w *HookWorker) WithMetrics(instruments *metrics.Instruments) *HookWorker {
	w.metrics = instruments
	return w
}

func NewHookWorker(pool *pgxpool.Pool, configs []HookConfig, secret logging.Secret, signer *botauth.Signer) *HookWorker {
	w := &HookWorker{pool: pool, hooks: make(map[string]HookConfig, len(configs)), http: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, secret: secret, signer: signer}
	for _, hook := range configs {
		w.hooks[hook.Name] = hook
	}
	return w
}

func (w *HookWorker) Timeout(*river.Job[HookArgs]) time.Duration {
	return 35 * time.Second
}

// NextRetry retries in 1, then 4 seconds instead of the client-wide default's
// minutes-long tail, so a transient hook failure settles while the publish is
// still the current one.
func (w *HookWorker) NextRetry(job *river.Job[HookArgs]) time.Time {
	return time.Now().Add(time.Duration(job.Attempt*job.Attempt) * time.Second)
}

func (w *HookWorker) Work(ctx context.Context, job *river.Job[HookArgs]) error {
	// Outcomes are written on a context that survives job cancellation, so a
	// shutdown right after the POST still records what happened.
	done := context.WithoutCancel(ctx)
	// fail closes the row on the last attempt; before it, the retry goes on
	// with the same row.
	fail := func(cause error, httpStatus *int) error {
		if job.Attempt < job.MaxAttempts {
			return cause
		}
		finishErr := w.finishWithin(done, job.Args.RunID, "failed", ReasonHookFailed, httpStatus)
		if finishErr == nil {
			w.metrics.Hook(ctx, "failed")
		}
		slog.ErrorContext(ctx, "deploy hook failed", "event", "deploy.hook_failed", "deploy_id", job.Args.RunID, "hook", job.Args.Name, "err", cause)
		return errors.Join(cause, finishErr)
	}
	tag, err := w.pool.Exec(ctx, `UPDATE deploys SET started_at = CASE WHEN $2 THEN now() ELSE started_at END, hook_http_status = NULL WHERE id = $1`, job.Args.RunID, job.Attempt == 1)
	if err != nil {
		return fail(fmt.Errorf("start deploy hook run %d: %w", job.Args.RunID, err), nil)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	hook, ok := w.hooks[job.Args.Name]
	if !ok {
		return w.finishWithin(done, job.Args.RunID, "failed", ReasonHookFailed, nil)
	}
	enabled, err := w.enabled(ctx, job.Args.Name)
	if err != nil {
		return fail(err, nil)
	}
	if !enabled {
		return w.finishWithin(done, job.Args.RunID, "failed", ReasonHookDisabled, nil)
	}

	statusCode, sendErr := w.send(ctx, hook, job.Args)
	var status *int
	if statusCode != 0 {
		status = &statusCode
	}
	if sendErr != nil {
		return fail(sendErr, status)
	}
	if err := w.finishWithin(done, job.Args.RunID, "succeeded", "", status); err != nil {
		return err
	}
	w.metrics.Hook(ctx, "succeeded")
	slog.InfoContext(ctx, "deploy hook succeeded", "event", "deploy.hook_succeeded", "deploy_id", job.Args.RunID, "hook", job.Args.Name)
	return nil
}

// enabled reports whether the hook is still switched on. A hook with no
// settings row is enabled.
func (w *HookWorker) enabled(ctx context.Context, name string) (bool, error) {
	var on bool
	err := w.pool.QueryRow(ctx, `SELECT enabled FROM deploy_hook_settings WHERE name = $1`, name).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read deploy hook %s setting: %w", name, err)
	}
	return on, nil
}

// finishWithin records an outcome under its own deadline.
func (w *HookWorker) finishWithin(ctx context.Context, runID int64, statusText, reason string, httpStatus *int) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return w.finish(ctx, runID, statusText, reason, httpStatus)
}

func (w *HookWorker) finish(ctx context.Context, runID int64, statusText, reason string, httpStatus *int) error {
	_, err := w.pool.Exec(ctx, `UPDATE deploys SET status = $2, detail = $3, finished_at = now(), failure_reason = $3, hook_http_status = $4 WHERE id = $1`,
		runID, statusText, reason, httpStatus)
	if err != nil {
		return fmt.Errorf("finish deploy hook run %d: %w", runID, err)
	}
	return nil
}

func (w *HookWorker) send(ctx context.Context, hook HookConfig, args HookArgs) (int, error) {
	tags := uniqueTags(args.Tags)
	if tags == nil {
		tags = []string{}
	}
	body, _ := json.Marshal(map[string]any{
		"event":      "site.content_changed",
		"reason":     args.Reason,
		"changed_at": args.ChangedAt.UTC().Format(time.RFC3339Nano),
		"tags":       tags,
	})
	return postDeployHook(ctx, w.http, hook.URL, w.secret, w.signer, body)
}

func postDeployHook(ctx context.Context, client *http.Client, target, secret logging.Secret, signer *botauth.Signer, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(target), bytes.NewReader(body))
	if err != nil {
		// The parse error quotes the URL, which carries a secret.
		return 0, errors.New("deploy hook: invalid hook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		SignHook(req, string(secret), body, time.Now())
	}
	if signer != nil {
		signer.SignRequest(req)
	}
	resp, err := client.Do(req)
	if err != nil {
		// Hook URLs carry their secret in the path: never log or store the URL.
		return 0, errors.New("deploy hook: request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("deploy hook returned %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func maskHookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "••••"
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	slash := strings.LastIndex(path, "/")
	last := path
	prefix := ""
	if slash >= 0 {
		prefix = path[:slash+1]
		last = path[slash+1:]
	} else {
		prefix = "/"
	}
	suffix := ""
	if len(last) > 4 {
		suffix = last[len(last)-4:]
	}
	return u.Scheme + "://" + u.Host + prefix + "••••" + suffix
}

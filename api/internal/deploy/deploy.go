// Package deploy rebuilds the static Astro site after published content changes.
//
// Flow: a write that touches published content bumps site_state.content_changed_at
// and inserts a StaticDeploy job in the same transaction. The job is scheduled
// `debounce` ahead and is unique while waiting, so a burst of publishes makes one
// deploy. The worker calls the deploy hook (for example a Cloudflare Pages or
// Netlify build hook); if content changed again while it ran, it snoozes and
// runs once more.
package deploy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

type StaticDeployArgs struct {
	Reason string `json:"reason"`
}

func (StaticDeployArgs) Kind() string { return "static_deploy" }

func (StaticDeployArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       "deploy",
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{
			// Reason is excluded on purpose: any pending deploy absorbs new requests.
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
}

var ErrHookNotConfigured = errors.New("deploy hook is not configured")

// Notifier implements content.PublicChangeNotifier.
type Notifier struct {
	client   *river.Client[pgx.Tx]
	settings Settings
}

func NewNotifier(client *river.Client[pgx.Tx], s Settings) *Notifier {
	return &Notifier{client: client, settings: s}
}

func (n *Notifier) PublicContentChangedTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `UPDATE site_state SET content_changed_at = now() WHERE id = 1`); err != nil {
		return err
	}
	if n.settings.HookURL == "" {
		return nil
	}
	_, err := n.client.InsertTx(ctx, tx, StaticDeployArgs{Reason: "content_changed"},
		&river.InsertOpts{ScheduledAt: time.Now().Add(n.settings.Debounce)})
	return err
}

// Trigger queues a deploy now (the admin "Deploy" button).
func (n *Notifier) Trigger(ctx context.Context) error {
	if n.settings.HookURL == "" {
		return ErrHookNotConfigured
	}
	_, err := n.client.Insert(ctx, StaticDeployArgs{Reason: "manual"}, nil)
	return err
}

type Worker struct {
	river.WorkerDefaults[StaticDeployArgs]
	pool     *pgxpool.Pool
	settings Settings
	http     *http.Client
}

func NewWorker(pool *pgxpool.Pool, s Settings) *Worker {
	return &Worker{pool: pool, settings: s, http: &http.Client{Timeout: 30 * time.Second}}
}

func (w *Worker) Work(ctx context.Context, job *river.Job[StaticDeployArgs]) error {
	var mark time.Time
	if err := w.pool.QueryRow(ctx, `SELECT content_changed_at FROM site_state WHERE id = 1`).Scan(&mark); err != nil {
		return err
	}
	var deployID int64
	if err := w.pool.QueryRow(ctx, `INSERT INTO deploys (status) VALUES ('running') RETURNING id`).Scan(&deployID); err != nil {
		return err
	}

	callErr := w.callHook(ctx, job.Args.Reason, mark)
	status, detail := "succeeded", ""
	if callErr != nil {
		status, detail = "failed", callErr.Error()
	}
	if _, err := w.pool.Exec(ctx, `UPDATE deploys SET status = $2, detail = $3, finished_at = now() WHERE id = $1`,
		deployID, status, detail); err != nil {
		return err
	}
	if callErr != nil {
		return callErr // River retries with backoff
	}

	// A publish that landed while this job ran was deduplicated into it; run again for it.
	var now time.Time
	if err := w.pool.QueryRow(ctx, `SELECT content_changed_at FROM site_state WHERE id = 1`).Scan(&now); err != nil {
		return err
	}
	if now.After(mark) {
		return river.JobSnooze(w.settings.Debounce)
	}
	return nil
}

func (w *Worker) callHook(ctx context.Context, reason string, changedAt time.Time) error {
	body, _ := json.Marshal(map[string]any{
		"event":      "site.content_changed",
		"reason":     reason,
		"changed_at": changedAt.UTC().Format(time.RFC3339Nano),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.settings.HookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("deploy hook: invalid hook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if w.settings.HookSecret != "" {
		mac := hmac.New(sha256.New, []byte(w.settings.HookSecret))
		mac.Write(body)
		req.Header.Set("X-CMS-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := w.http.Do(req)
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

type Deploy struct {
	ID         int64      `json:"id"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func Recent(ctx context.Context, pool *pgxpool.Pool) ([]Deploy, error) {
	rows, err := pool.Query(ctx, `SELECT id, status, detail, started_at, finished_at FROM deploys ORDER BY id DESC LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Deploy{}
	for rows.Next() {
		var d Deploy
		if err := rows.Scan(&d.ID, &d.Status, &d.Detail, &d.StartedAt, &d.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

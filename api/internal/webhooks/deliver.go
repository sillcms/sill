package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/botauth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/model"
	"gocms/api/internal/redirects"
)

// DeliveryTimeout bounds one POST, from dial to the end of the response.
const DeliveryTimeout = 10 * time.Second

// DeliverArgs carries the payload already rendered at enqueue time, so a
// retry sends the same bytes and the entry may since have changed or gone.
type DeliverArgs struct {
	EndpointID uuid.UUID       `json:"endpoint_id"`
	Event      string          `json:"event"`
	Payload    json.RawMessage `json:"payload"`
}

func (DeliverArgs) Kind() string { return "webhook_delivery" }

// River's default retry policy backs off by attempt^4 seconds, so ten
// attempts span roughly five hours.
func (DeliverArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: "webhooks", MaxAttempts: 10}
}

// Payload is the JSON body of every delivery. It never carries the entry body.
type Payload struct {
	Event     string    `json:"event"`
	EntryID   uuid.UUID `json:"entry_id"`
	Type      string    `json:"type"`
	Lang      string    `json:"lang"`
	Slug      string    `json:"slug"`
	URL       string    `json:"url"`
	Timestamp time.Time `json:"timestamp"`
}

// Notifier implements content.EntryEventNotifier.
type Notifier struct {
	client  *river.Client[pgx.Tx]
	siteURL string
	model   *model.Model
}

func NewNotifier(client *river.Client[pgx.Tx], siteURL string) *Notifier {
	return &Notifier{client: client, siteURL: strings.TrimRight(siteURL, "/"), model: content.DeclaredModel()}
}

// WithModel makes entry addresses follow the same model as the content store
// a test or the server wired the notifier to.
func (n *Notifier) WithModel(m *model.Model) *Notifier {
	n.model = m
	return n
}

// EntryEventTx queues one delivery per endpoint subscribed to event.
func (n *Notifier) EntryEventTx(ctx context.Context, tx pgx.Tx, event string, e content.Entry) error {
	rows, err := tx.Query(ctx, `SELECT id FROM webhook_endpoints WHERE $1 = ANY (events) ORDER BY id`, event)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil || len(ids) == 0 {
		return err
	}
	langs, err := redirects.AllLanguages(ctx, tx)
	if err != nil {
		return err
	}
	ref := redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang, Homepage: e.WasHomepage}
	if !ref.Homepage {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE id = $1 AND `+redirects.IsHomepage+`)`, e.ID).Scan(&ref.Homepage); err != nil {
			return err
		}
	}
	url := redirects.EntryPathForModel(ref, langs, n.model)
	if url != "" { // Empty for a type without pages.
		url = n.siteURL + url
	}
	payload, err := json.Marshal(Payload{
		Event: event, EntryID: e.ID, Type: e.Type, Lang: e.Lang, Slug: e.Slug,
		URL: url, Timestamp: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	params := make([]river.InsertManyParams, len(ids))
	for i, id := range ids {
		params[i] = river.InsertManyParams{Args: DeliverArgs{EndpointID: id, Event: event, Payload: payload}}
	}
	_, err = n.client.InsertManyTx(ctx, tx, params)
	return err
}

type Worker struct {
	river.WorkerDefaults[DeliverArgs]
	pool   *pgxpool.Pool
	http   *http.Client
	signer *botauth.Signer
}

// NewWorker delivers through a client that refuses non-public addresses unless
// allowPrivate is set for local development. Redirects are never followed. A
// nil signer skips the Web Bot Auth signature.
func NewWorker(pool *pgxpool.Pool, signer *botauth.Signer, allowPrivate bool) *Worker {
	client := botauth.PublicHTTPClient(DeliveryTimeout)
	if allowPrivate {
		client = &http.Client{
			Timeout:       DeliveryTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Worker{pool: pool, http: client, signer: signer}
}

func (w *Worker) Timeout(*river.Job[DeliverArgs]) time.Duration {
	return DeliveryTimeout + 5*time.Second
}

func (w *Worker) Work(ctx context.Context, job *river.Job[DeliverArgs]) error {
	var target, secret string
	err := w.pool.QueryRow(ctx, `SELECT url, secret FROM webhook_endpoints WHERE id = $1`, job.Args.EndpointID).
		Scan(&target, &secret)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	attemptedAt := time.Now()
	status, sendErr := w.send(ctx, target, secret, job)
	detail := ""
	if sendErr != nil {
		detail = sendErr.Error()
	}
	// A slow earlier attempt must not overwrite a newer outcome.
	_, err = w.pool.Exec(context.WithoutCancel(ctx), `UPDATE webhook_endpoints
		SET last_status = $2, last_error = $3, last_delivery_at = $4
		WHERE id = $1 AND (last_delivery_at IS NULL OR last_delivery_at <= $4)`,
		job.Args.EndpointID, status, detail, attemptedAt)
	return errors.Join(sendErr, err)
}

// send returns the response status, or nil when no response arrived.
func (w *Worker) send(ctx context.Context, target, secret string, job *river.Job[DeliverArgs]) (*int, error) {
	body := []byte(job.Args.Payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("webhook: invalid URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CMS-Event", job.Args.Event)
	req.Header.Set("X-CMS-Delivery", strconv.FormatInt(job.ID, 10))
	deploy.SignHook(req, secret, body, time.Now())
	if w.signer != nil {
		w.signer.SignRequest(req)
	}
	resp, err := w.http.Do(req)
	if err != nil {
		// The URL can carry a token in its query; keep it out of last_error.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return nil, fmt.Errorf("webhook: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	status := resp.StatusCode
	if status < 200 || status > 299 {
		return &status, fmt.Errorf("webhook returned %d", status)
	}
	return &status, nil
}

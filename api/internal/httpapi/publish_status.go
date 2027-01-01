package httpapi

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	"gocms/api/internal/settings"
)

type publishStatusChange struct {
	Kind      string           `json:"kind"`
	Summary   string           `json:"summary"`
	Actor     *deploy.RunActor `json:"actor"`
	CreatedAt time.Time        `json:"created_at"`
	EntryID   *uuid.UUID       `json:"entry_id"`
}

type publishStatus struct {
	State      string                `json:"state"`
	Count      int                   `json:"count"`
	More       int                   `json:"more"`
	GoesLiveAt *time.Time            `json:"goes_live_at"`
	Now        time.Time             `json:"now"`
	RunID      *int64                `json:"run_id"`
	Changes    []publishStatusChange `json:"changes"`
	Hidden     int                   `json:"hidden"`
}

type publishStatusRow struct {
	publishStatusChange
	order int64
}

type publishStatusPayloadChange struct {
	ID      int64      `json:"id"`
	Kind    string     `json:"kind"`
	ActorID *uuid.UUID `json:"actor_id"`
	EntryID *uuid.UUID `json:"entry_id"`
	Summary string     `json:"summary"`
	At      time.Time  `json:"at"`
}

func (p publishStatusPayloadChange) row() publishStatusRow {
	row := publishStatusRow{
		order:               p.ID,
		publishStatusChange: publishStatusChange{Kind: p.Kind, Summary: p.Summary, CreatedAt: p.At, EntryID: p.EntryID},
	}
	if p.ActorID != nil {
		row.Actor = &deploy.RunActor{ID: *p.ActorID}
	}
	return row
}

// registerPublishStatusRoute mounts the shell's polling route before the
// authenticated admin group so its passive session middleware does not count
// the poll as activity.
func registerPublishStatusRoute(app *fiber.App, d Deps, secureCookie bool) {
	passiveAuth := auth.MiddlewareWithConfig(d.Auth, auth.MiddlewareConfig{
		SecureCookie: secureCookie,
		Passive:      true,
	})
	app.Get("/api/v1/admin/publish-status", passiveAuth, auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		u, _ := auth.UserFromContext(c)
		out := publishStatus{State: "idle", Now: time.Now(), Changes: []publishStatusChange{}}
		if d.Settings == nil {
			return sendData(c, fiber.StatusOK, out)
		}
		mode, err := d.Settings.RenderMode(c.Context())
		if err != nil {
			return err
		}
		if mode != settings.RenderStatic {
			return sendData(c, fiber.StatusOK, out)
		}

		// One snapshot: a publish that starts or ends between two reads would
		// count its changes twice or lose them.
		err = pgx.BeginTxFunc(c.Context(), d.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			return readPublishStatus(c.Context(), tx, d, u, &out)
		})
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, out)
	})
}

func readPublishStatus(ctx context.Context, tx pgx.Tx, d Deps, u *auth.User, out *publishStatus) error {
	pending, publishNow, err := pendingPublishStatusChanges(ctx, tx)
	if err != nil {
		return err
	}
	running, err := runningPublish(ctx, tx)
	if err != nil {
		return err
	}
	latestFinishedID, latestFinishedStatus, err := latestFinishedPublish(ctx, tx)
	if err != nil {
		return err
	}
	held, err := heldPublishStatusChanges(ctx, tx, u)
	if err != nil {
		return err
	}
	onlyByHand, err := uploadsOnlyByHand(ctx, tx, d)
	if err != nil {
		return err
	}
	retry, err := queuedRetry(ctx, tx)
	if err != nil {
		return err
	}
	publishNow = publishNow || retry.waiting
	waiting := publishNow || len(pending) != 0
	out.Count = held.count + len(running.rows) + len(pending)
	switch {
	case running.id != nil && (!onlyByHand || running.byHand):
		out.State = "publishing"
		out.Count -= len(pending)
		out.More = len(pending)
	case waiting && latestFinishedStatus == "failed" && !retry.fresh:
		out.State = "failed"
	case waiting && (!onlyByHand || publishNow):
		out.State = "waiting"
	case out.Count != 0:
		out.State = "held"
	}
	if out.State == "waiting" || out.State == "failed" {
		out.GoesLiveAt, err = queuedPublishStart(ctx, tx)
		if err != nil {
			return err
		}
	}
	out.RunID = running.id
	if out.RunID == nil {
		out.RunID = latestFinishedID
	}
	rows := append(append(pending, running.rows...), held.rows...)
	if err := fillPublishStatusActors(ctx, tx, rows); err != nil {
		return err
	}
	out.Changes, out.Hidden, err = publishStatusChangesFor(ctx, tx, u, rows)
	if err != nil {
		return err
	}
	out.Hidden += held.count - held.readable
	if mayReadRuns(u) {
		out.Hidden = 0
	}
	return nil
}

// uploadsOnlyByHand reports whether changes wait for a publish by hand: a host
// is connected here and automatic publishing to it doesn't run.
func uploadsOnlyByHand(ctx context.Context, tx pgx.Tx, d Deps) (bool, error) {
	if !d.PublishingUploadsConfigured || d.PublishingHostEnv != nil {
		return false, nil
	}
	var byHand bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_connections
		WHERE NOT enabled OR restored OR NOT auto_publish)`).Scan(&byHand)
	return byHand, err
}

// pendingPublishStatusChanges reads the updates that wait for a publish, and
// whether a publish by hand is among the waiting work.
func pendingPublishStatusChanges(ctx context.Context, tx pgx.Tx) ([]publishStatusRow, bool, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, actor_id, summary, created_at, entry_id
		FROM pending_publish_changes WHERE kind <> $1 AND kind <> $2
		ORDER BY id`, deploy.KindTagsOnly, deploy.KindRepurge)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []publishStatusRow{}
	publishNow := false
	for rows.Next() {
		var change publishStatusPayloadChange
		if err := rows.Scan(&change.ID, &change.Kind, &change.ActorID, &change.Summary, &change.At, &change.EntryID); err != nil {
			return nil, false, err
		}
		if !deploy.CountsAsUpdate(change.Kind) {
			publishNow = true
			continue
		}
		out = append(out, change.row())
	}
	return out, publishNow, rows.Err()
}

// retryStatus is Run again on a past publish. It has a job of its own and
// leaves no pending change.
type retryStatus struct {
	waiting bool // River will start a retry, for the first time or again.
	fresh   bool // Among them is one that has not started yet.
}

func queuedRetry(ctx context.Context, tx pgx.Tx) (retryStatus, error) {
	var out retryStatus
	// A retry that started has a run newer than the one it repeats.
	err := tx.QueryRow(ctx, `SELECT COALESCE(bool_or(fresh OR state IN ('retryable', 'scheduled')), false), COALESCE(bool_or(fresh), false)
		FROM (SELECT j.state, NOT EXISTS (SELECT 1 FROM deploys
				WHERE id > (j.args->'retry'->>'of')::bigint AND job_id = j.id) AS fresh
			FROM river_job j
			WHERE j.kind = 'static_deploy' AND j.state IN ('available', 'pending', 'retryable', 'running', 'scheduled')
			AND j.args->'retry' IS NOT NULL) retries`).Scan(&out.waiting, &out.fresh)
	return out, err
}

type runningPublishStatus struct {
	id     *int64
	byHand bool
	rows   []publishStatusRow
}

func runningPublish(ctx context.Context, tx pgx.Tx) (runningPublishStatus, error) {
	var id int64
	var payload struct {
		Changes []publishStatusPayloadChange `json:"changes"`
	}
	var retry bool
	err := tx.QueryRow(ctx, `SELECT id, payload, EXISTS (SELECT 1 FROM river_job j WHERE j.id = d.job_id AND j.args->'retry' IS NOT NULL)
		FROM deploys d
		WHERE status = 'running' AND kind IN ('unknown', 'publish', 'republish') AND payload IS NOT NULL
		ORDER BY id DESC LIMIT 1`).Scan(&id, &payload, &retry)
	if errors.Is(err, pgx.ErrNoRows) {
		return runningPublishStatus{}, nil
	}
	if err != nil {
		return runningPublishStatus{}, err
	}
	out := runningPublishStatus{id: &id, byHand: retry}
	for _, change := range payload.Changes {
		if change.Kind == deploy.KindRepublish {
			out.byHand = true
		}
		if deploy.CountsAsUpdate(change.Kind) {
			out.rows = append(out.rows, change.row())
		}
	}
	return out, nil
}

func fillPublishStatusActors(ctx context.Context, tx pgx.Tx, rows []publishStatusRow) error {
	ids := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, row := range rows {
		if row.Actor == nil || seen[row.Actor.ID] {
			continue
		}
		seen[row.Actor.ID] = true
		ids = append(ids, row.Actor.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	names := map[uuid.UUID]string{}
	queried, err := tx.Query(ctx, `SELECT id, name FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	defer queried.Close()
	for queried.Next() {
		var id uuid.UUID
		var name string
		if err := queried.Scan(&id, &name); err != nil {
			return err
		}
		names[id] = name
	}
	if err := queried.Err(); err != nil {
		return err
	}
	for i := range rows {
		if rows[i].Actor == nil {
			continue
		}
		name, ok := names[rows[i].Actor.ID]
		if !ok {
			rows[i].Actor = nil
			continue
		}
		rows[i].Actor.Name = name
	}
	return nil
}

// heldPublishStatus is what was built but not uploaded: how many updates, how
// many of them the caller may read, and the newest 50 of those.
type heldPublishStatus struct {
	count    int
	readable int
	rows     []publishStatusRow
}

// heldPublishStatusChanges reads the updates that were built but not uploaded
// since the last run that did upload. A failed publish by hand uploads
// nothing, so it leaves them held. The read rule comes before the limit, so an
// author's own update is found behind any number of others. Runs recorded
// before a run kept its held updates count by their entries and are listed as
// one row.
func heldPublishStatusChanges(ctx context.Context, tx pgx.Tx, u *auth.User) (heldPublishStatus, error) {
	var out heldPublishStatus
	var changes []publishStatusPayloadChange
	err := tx.QueryRow(ctx, `WITH skipped AS (
			SELECT id, kind, actor_id, summary, started_at, payload->'held' AS held,
				COALESCE((payload->>'changes_count')::int, GREATEST(jsonb_array_length(COALESCE(payload->'entry_ids', '[]')), 1)) AS count
			FROM deploys
			WHERE status = 'succeeded' AND kind IN ('unknown', 'publish', 'republish')
			AND COALESCE((payload->>'upload_skipped')::boolean, false)
			AND EXISTS (SELECT 1 FROM host_connections)
			AND id > (SELECT COALESCE(max(id), 0) FROM deploys
				WHERE status = 'succeeded' AND kind IN ('unknown', 'publish', 'republish')
				AND NOT COALESCE((payload->>'upload_skipped')::boolean, false))
		), readable AS (
			SELECT * FROM (
				SELECT h.id, h.kind, h.actor_id, h.entry_id, h.summary, h.at
				FROM skipped, jsonb_to_recordset(skipped.held)
					AS h(id bigint, kind text, actor_id uuid, entry_id uuid, summary text, at timestamptz)
				UNION ALL
				SELECT id, kind, actor_id, NULL, summary, started_at FROM skipped WHERE held IS NULL AND count > 0
			) updates WHERE $1 OR actor_id = $2
		)
		SELECT (SELECT COALESCE(sum(count), 0) FROM skipped), (SELECT count(*) FROM readable),
			(SELECT COALESCE(jsonb_agg(newest), '[]') FROM (SELECT * FROM readable ORDER BY at DESC, id DESC LIMIT 50) newest)`,
		mayReadRuns(u), u.ID).Scan(&out.count, &out.readable, &changes)
	if err != nil {
		return out, err
	}
	for _, change := range changes {
		out.rows = append(out.rows, change.row())
	}
	return out, nil
}

func latestFinishedPublish(ctx context.Context, tx pgx.Tx) (*int64, string, error) {
	var id int64
	var status string
	err := tx.QueryRow(ctx, `SELECT id, status FROM deploys
		WHERE status <> 'running' AND kind IN ('unknown', 'publish', 'republish')
		ORDER BY id DESC LIMIT 1`).Scan(&id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return &id, status, nil
}

func queuedPublishStart(ctx context.Context, tx pgx.Tx) (*time.Time, error) {
	var at *time.Time
	err := tx.QueryRow(ctx, `SELECT scheduled_at FROM river_job
		WHERE kind = 'static_deploy' AND state IN ('available', 'pending', 'retryable', 'scheduled')
		AND COALESCE((args->>'address_purge')::boolean, false) = false
		ORDER BY scheduled_at, id LIMIT 1`).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return at, err
}

// publishStatusChangesFor applies the publishing history's read rules, then
// checks every entry id in one query. A caller who may read runs gets the same
// blanking as the run list; anyone else gets only changes they made, and
// the rest is counted as hidden.
func publishStatusChangesFor(ctx context.Context, tx pgx.Tx, u *auth.User, rows []publishStatusRow) ([]publishStatusChange, int, error) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].order > rows[j].order
		}
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	visible := []publishStatusRow{}
	hidden := 0
	readRuns := mayReadRuns(u)
	for _, row := range rows {
		own := row.Actor != nil && row.Actor.ID == u.ID
		if !readRuns && !own {
			hidden++
			continue
		}
		if readRuns {
			blanked := runFor(u, deploy.Run{Kind: row.Kind, Summary: row.Summary, Actor: row.Actor})
			row.Summary = blanked.Summary
			row.Actor = blanked.Actor
		}
		visible = append(visible, row)
	}
	visible = visible[:min(len(visible), 50)]
	if err := filterAccessibleEntryIDs(ctx, tx, u, visible); err != nil {
		return nil, 0, err
	}
	out := []publishStatusChange{}
	for _, row := range visible {
		// A token gets no more than its scopes, also about its owner's own
		// changes: past the entries it may open, the run list's blanking holds.
		if u.Scopes != nil && row.EntryID == nil {
			row.Summary = runFor(u, deploy.Run{Kind: row.Kind, Summary: row.Summary}).Summary
		}
		out = append(out, row.publishStatusChange)
	}
	return out, hidden, nil
}

func filterAccessibleEntryIDs(ctx context.Context, tx pgx.Tx, u *auth.User, rows []publishStatusRow) error {
	ids := []uuid.UUID{}
	seen := map[uuid.UUID]bool{}
	for _, row := range rows {
		if row.EntryID == nil || seen[*row.EntryID] {
			continue
		}
		seen[*row.EntryID] = true
		ids = append(ids, *row.EntryID)
	}
	if len(ids) == 0 {
		return nil
	}
	authors := map[uuid.UUID]*uuid.UUID{}
	entries, err := tx.Query(ctx, `SELECT id, author_id FROM entries WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	defer entries.Close()
	for entries.Next() {
		var id uuid.UUID
		var author *uuid.UUID
		if err := entries.Scan(&id, &author); err != nil {
			return err
		}
		authors[id] = author
	}
	if err := entries.Err(); err != nil {
		return err
	}
	for i := range rows {
		if rows[i].EntryID == nil {
			continue
		}
		author, exists := authors[*rows[i].EntryID]
		if !exists || !auth.CanAccessEntry(u, author) {
			rows[i].EntryID = nil
		}
	}
	return nil
}

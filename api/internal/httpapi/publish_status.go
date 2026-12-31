package httpapi

import (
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
	order  int64
	weight int
}

type publishStatusPayload struct {
	Changes []struct {
		ID      int64      `json:"id"`
		Kind    string     `json:"kind"`
		ActorID *uuid.UUID `json:"actor_id"`
		EntryID *uuid.UUID `json:"entry_id"`
		Summary string     `json:"summary"`
		At      time.Time  `json:"at"`
	} `json:"changes"`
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

		pending, publishNow, err := pendingPublishStatusChanges(c, d)
		if err != nil {
			return err
		}
		running, runID, err := runningPublishStatusChanges(c, d)
		if err != nil {
			return err
		}
		latestFinishedID, latestFinishedStatus, err := latestFinishedPublish(c, d)
		if err != nil {
			return err
		}
		held, heldCount, heldRunID, err := heldPublishStatusChanges(c, d, latestFinishedID)
		if err != nil {
			return err
		}
		onlyByHand, err := uploadsOnlyByHand(c, d)
		if err != nil {
			return err
		}
		onlyByHand = onlyByHand && !publishNow
		waiting := publishNow || len(pending) != 0
		var rows []publishStatusRow
		switch {
		case runID != nil:
			out.State = "publishing"
			out.Count = len(running)
			out.More = len(pending)
			out.RunID = runID
			rows = mergePublishStatusChanges(pending, running)
		case waiting && latestFinishedStatus == "failed":
			out.State = "failed"
			out.Count = len(pending)
			out.RunID = latestFinishedID
			rows = pending
		case waiting && !onlyByHand:
			out.State = "waiting"
			out.Count = heldCount + len(pending)
			rows = mergePublishStatusChanges(pending, held)
		case waiting || heldCount != 0:
			out.State = "held"
			out.Count = heldCount + len(pending)
			out.RunID = heldRunID
			rows = mergePublishStatusChanges(pending, held)
		}
		if out.State == "waiting" || out.State == "failed" {
			out.GoesLiveAt, err = queuedPublishStart(c, d)
			if err != nil {
				return err
			}
		}
		if len(rows) != 0 {
			out.Changes, out.Hidden, err = publishStatusChangesFor(c, d, u, rows)
			if err != nil {
				return err
			}
		}
		if out.RunID == nil {
			out.RunID = latestFinishedID
		}
		return sendData(c, fiber.StatusOK, out)
	})
}

// uploadsOnlyByHand reports whether changes wait for a publish by hand: a host
// is connected here and automatic publishing to it doesn't run.
func uploadsOnlyByHand(c fiber.Ctx, d Deps) (bool, error) {
	if !d.PublishingUploadsConfigured || d.PublishingHostEnv != nil {
		return false, nil
	}
	var byHand bool
	err := d.Pool.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM host_connections
		WHERE NOT enabled OR restored OR NOT auto_publish)`).Scan(&byHand)
	return byHand, err
}

// pendingPublishStatusChanges reads the updates that wait for a publish, and
// whether a publish by hand is among the waiting work.
func pendingPublishStatusChanges(c fiber.Ctx, d Deps) ([]publishStatusRow, bool, error) {
	rows, err := d.Pool.Query(c.Context(), `SELECT c.id, c.kind, c.actor_id, users.name, c.summary, c.created_at, c.entry_id
		FROM pending_publish_changes c LEFT JOIN users ON users.id = c.actor_id
		WHERE c.kind <> $1 AND c.kind <> $2
		ORDER BY c.id`, deploy.KindTagsOnly, deploy.KindRepurge)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []publishStatusRow{}
	publishNow := false
	for rows.Next() {
		change, order, err := scanPublishStatusRow(rows)
		if err != nil {
			return nil, false, err
		}
		if !deploy.CountsAsUpdate(change.Kind) {
			publishNow = true
			continue
		}
		change.order = order
		out = append(out, change)
	}
	return out, publishNow, rows.Err()
}

type publishStatusScanner interface {
	Scan(dest ...any) error
}

func scanPublishStatusRow(row publishStatusScanner) (publishStatusRow, int64, error) {
	var change publishStatusRow
	var order int64
	var actorID *uuid.UUID
	var actorName *string
	err := row.Scan(&order, &change.Kind, &actorID, &actorName, &change.Summary, &change.CreatedAt, &change.EntryID)
	if actorID != nil && actorName != nil {
		change.Actor = &deploy.RunActor{ID: *actorID, Name: *actorName}
	}
	change.weight = 1
	return change, order, err
}

func runningPublishStatusChanges(c fiber.Ctx, d Deps) ([]publishStatusRow, *int64, error) {
	var runID int64
	var payload publishStatusPayload
	err := d.Pool.QueryRow(c.Context(), `SELECT id, payload FROM deploys
		WHERE status = 'running' AND kind IN ('unknown', 'publish', 'republish') AND payload IS NOT NULL
		ORDER BY id DESC LIMIT 1`).Scan(&runID, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	out := []publishStatusRow{}
	for _, c := range payload.Changes {
		if !deploy.CountsAsUpdate(c.Kind) {
			continue
		}
		row := publishStatusRow{
			order:  c.ID,
			weight: 1,
			publishStatusChange: publishStatusChange{
				Kind:      c.Kind,
				Summary:   c.Summary,
				CreatedAt: c.At,
				EntryID:   c.EntryID,
			},
		}
		if c.ActorID != nil {
			row.Actor = &deploy.RunActor{ID: *c.ActorID}
		}
		out = append(out, row)
	}
	if err := fillPublishStatusActors(c, d, out); err != nil {
		return nil, nil, err
	}
	return out, &runID, nil
}

func fillPublishStatusActors(c fiber.Ctx, d Deps, rows []publishStatusRow) error {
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
	queried, err := d.Pool.Query(c.Context(), `SELECT id, name FROM users WHERE id = ANY($1)`, ids)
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

func heldPublishStatusChanges(c fiber.Ctx, d Deps, latestFinishedID *int64) ([]publishStatusRow, int, *int64, error) {
	if latestFinishedID == nil {
		return nil, 0, nil, nil
	}
	var connected bool
	if err := d.Pool.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM host_connections)`).Scan(&connected); err != nil {
		return nil, 0, nil, err
	}
	if !connected {
		return nil, 0, nil, nil
	}
	var newestSkipped int64
	err := d.Pool.QueryRow(c.Context(), `SELECT id FROM deploys
		WHERE status = 'succeeded' AND kind IN ('unknown', 'publish', 'republish')
		AND COALESCE((payload->>'upload_skipped')::boolean, false)
		ORDER BY id DESC LIMIT 1`).Scan(&newestSkipped)
	if errors.Is(err, pgx.ErrNoRows) || newestSkipped != *latestFinishedID {
		return nil, 0, nil, nil
	}
	if err != nil {
		return nil, 0, nil, err
	}
	var count int
	if err := d.Pool.QueryRow(c.Context(), `WITH last_upload AS (
			SELECT COALESCE(max(id), 0) AS id FROM deploys
			WHERE status = 'succeeded' AND kind IN ('unknown', 'publish', 'republish')
			AND NOT COALESCE((payload->>'upload_skipped')::boolean, false)
		)
		SELECT COALESCE(sum((payload->>'changes_count')::int), 0) FROM deploys, last_upload
		WHERE deploys.status = 'succeeded' AND deploys.kind IN ('unknown', 'publish', 'republish')
		AND deploys.id > last_upload.id
		AND COALESCE((deploys.payload->>'upload_skipped')::boolean, false)`).Scan(&count); err != nil {
		return nil, 0, nil, err
	}
	if count == 0 {
		return nil, 0, nil, nil
	}
	rows, err := d.Pool.Query(c.Context(), `WITH last_upload AS (
			SELECT COALESCE(max(id), 0) AS id FROM deploys
			WHERE status = 'succeeded' AND kind IN ('unknown', 'publish', 'republish')
			AND NOT COALESCE((payload->>'upload_skipped')::boolean, false)
		)
		SELECT deploys.id, deploys.kind, deploys.actor_id, users.name, deploys.summary, deploys.started_at,
			COALESCE((deploys.payload->>'changes_count')::int, 0)
		FROM deploys CROSS JOIN last_upload LEFT JOIN users ON users.id = deploys.actor_id
		WHERE deploys.status = 'succeeded' AND deploys.kind IN ('unknown', 'publish', 'republish')
		AND deploys.id > last_upload.id
		AND COALESCE((deploys.payload->>'upload_skipped')::boolean, false)
		ORDER BY deploys.id DESC LIMIT 50`)
	if err != nil {
		return nil, 0, nil, err
	}
	defer rows.Close()
	out := []publishStatusRow{}
	for rows.Next() {
		var row publishStatusRow
		var actorID *uuid.UUID
		var actorName *string
		if err := rows.Scan(&row.order, &row.Kind, &actorID, &actorName, &row.Summary, &row.CreatedAt, &row.weight); err != nil {
			return nil, 0, nil, err
		}
		if actorID != nil && actorName != nil {
			row.Actor = &deploy.RunActor{ID: *actorID, Name: *actorName}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}
	return out, count, &newestSkipped, nil
}

func latestFinishedPublish(c fiber.Ctx, d Deps) (*int64, string, error) {
	var id int64
	var status string
	err := d.Pool.QueryRow(c.Context(), `SELECT id, status FROM deploys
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

func queuedPublishStart(c fiber.Ctx, d Deps) (*time.Time, error) {
	var at *time.Time
	err := d.Pool.QueryRow(c.Context(), `SELECT scheduled_at FROM river_job
		WHERE kind = 'static_deploy' AND state IN ('available', 'pending', 'retryable', 'scheduled')
		AND COALESCE((args->>'address_purge')::boolean, false) = false
		ORDER BY scheduled_at, id LIMIT 1`).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return at, err
}

func mergePublishStatusChanges(first, second []publishStatusRow) []publishStatusRow {
	all := append(append([]publishStatusRow{}, first...), second...)
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].order > all[j].order
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	return all
}

// publishStatusChangesFor applies the publishing history's read rules, then
// checks every entry id in one query. A caller who may read runs gets the same
// blanking as the run list; anyone else gets only changes they made.
func publishStatusChangesFor(c fiber.Ctx, d Deps, u *auth.User, rows []publishStatusRow) ([]publishStatusChange, int, error) {
	rows = mergePublishStatusChanges(rows, nil)
	visible := []publishStatusRow{}
	hidden := 0
	readRuns := mayReadRuns(u)
	for _, row := range rows {
		own := row.Actor != nil && u != nil && row.Actor.ID == u.ID
		if !readRuns && !own {
			hidden += max(row.weight, 1)
			continue
		}
		if readRuns {
			blanked := runFor(u, deploy.Run{Kind: row.Kind, Summary: row.Summary, Actor: row.Actor})
			row.Summary = blanked.Summary
			row.Actor = blanked.Actor
		}
		visible = append(visible, row)
	}
	if err := filterAccessibleEntryIDs(c, d, u, visible); err != nil {
		return nil, 0, err
	}
	out := []publishStatusChange{}
	for i, row := range visible {
		if i == 50 {
			break
		}
		out = append(out, row.publishStatusChange)
	}
	return out, hidden, nil
}

func filterAccessibleEntryIDs(c fiber.Ctx, d Deps, u *auth.User, rows []publishStatusRow) error {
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
	entries, err := d.Pool.Query(c.Context(), `SELECT id, author_id FROM entries WHERE id = ANY($1)`, ids)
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

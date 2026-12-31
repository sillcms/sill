package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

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

// registerPublishStatusRoute mounts the shell's polling route before the
// authenticated admin group so its passive session middleware does not count
// the poll as activity.
func registerPublishStatusRoute(app *fiber.App, d Deps, secureCookie bool) {
	passiveAuth := auth.MiddlewareWithConfig(d.Auth, auth.MiddlewareConfig{
		SecureCookie: secureCookie,
		Passive:      true,
	})
	app.Get("/api/v1/admin/publish-status", passiveAuth, auth.Require(auth.CapEntriesRead), func(c fiber.Ctx) error {
		if d.Settings == nil {
			return sendData(c, fiber.StatusOK, publishStatus{State: "idle", Now: time.Now(), Changes: []publishStatusChange{}})
		}
		mode, err := d.Settings.RenderMode(c.Context())
		if err != nil {
			return err
		}
		if mode != settings.RenderStatic {
			return sendData(c, fiber.StatusOK, publishStatus{State: "idle", Now: time.Now(), Changes: []publishStatusChange{}})
		}

		var count int
		if err := d.Pool.QueryRow(c.Context(), `SELECT count(*) FROM pending_publish_changes
			WHERE kind <> $1 AND kind <> $2`, deploy.KindTagsOnly, deploy.KindRepurge).Scan(&count); err != nil {
			return err
		}
		out := publishStatus{State: "idle", Now: time.Now(), Changes: []publishStatusChange{}}
		if count == 0 {
			return sendData(c, fiber.StatusOK, out)
		}

		var goesLiveAt *time.Time
		if err := d.Pool.QueryRow(c.Context(), `SELECT scheduled_at FROM river_job
			WHERE kind = 'static_deploy' AND state IN ('available', 'pending', 'retryable', 'scheduled')
			AND COALESCE((args->>'address_purge')::boolean, false) = false
			ORDER BY scheduled_at, id LIMIT 1`).Scan(&goesLiveAt); err != nil {
			return err
		}
		out.State = "waiting"
		out.Count = count
		out.GoesLiveAt = goesLiveAt

		rows, err := d.Pool.Query(c.Context(), `SELECT c.kind, c.actor_id, users.name, c.summary, c.created_at, c.entry_id
			FROM pending_publish_changes c LEFT JOIN users ON users.id = c.actor_id
			WHERE c.kind <> $1 AND c.kind <> $2
			ORDER BY c.id DESC LIMIT 50`, deploy.KindTagsOnly, deploy.KindRepurge)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var change publishStatusChange
			var actorID *uuid.UUID
			var actorName *string
			if err := rows.Scan(&change.Kind, &actorID, &actorName, &change.Summary, &change.CreatedAt, &change.EntryID); err != nil {
				return err
			}
			if actorID != nil && actorName != nil {
				change.Actor = &deploy.RunActor{ID: *actorID, Name: *actorName}
			}
			out.Changes = append(out.Changes, change)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, out)
	})
}

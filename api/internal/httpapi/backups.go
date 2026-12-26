package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
)

// restoreFence refuses every write while a restore runs, whatever the
// caller signed in with; the restore would discard it. A write it admits
// holds the restore back until the request ends. Without a backup store it
// lets everything through.
func restoreFence(b *backups.Store) fiber.Handler {
	return func(c fiber.Ctx) error {
		if b == nil {
			return c.Next()
		}
		switch c.Method() {
		case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
			return c.Next()
		}
		release, err := b.AdmitWrite(c.Context())
		if errors.Is(err, backups.ErrFenced) {
			return refuseForRestore(c)
		}
		if err != nil {
			return err
		}
		defer release()
		return c.Next()
	}
}

// stopReads refuses every request that reaches it while a restore replaces the
// database, before anything reads a table that the restore needs.
func stopReads(b *backups.Store) fiber.Handler {
	return func(c fiber.Ctx) error {
		if b != nil && b.ReadsStopped() {
			return refuseForRestore(c)
		}
		return c.Next()
	}
}

func refuseForRestore(c fiber.Ctx) error {
	c.Set(fiber.HeaderRetryAfter, "300")
	return fiber.NewError(fiber.StatusServiceUnavailable, "a backup is being restored; try again when it finishes")
}

func registerBackupRoutes(adm fiber.Router, d Deps) {
	userID := func(c fiber.Ctx) uuid.UUID {
		if u, ok := auth.UserFromContext(c); ok {
			return u.ID
		}
		return uuid.Nil
	}
	guard := auth.Require(auth.CapBackupsManage)

	adm.Get("/backups", guard, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		list, err := d.Backups.List(c.Context(), limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/backups", guard, idempotentCreate(d), func(c fiber.Ctx) error {
		b, err := d.Backups.Create(c.Context(), userID(c))
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: b.ID.String()})
		return sendData(c, fiber.StatusAccepted, b)
	})
	adm.Get("/backups/status", guard, func(c fiber.Ctx) error {
		st, err := d.Backups.Status(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, st)
	})
	adm.Get("/backups/drills", guard, func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		kind := c.Query("kind")
		if kind != "" && kind != "drill" && kind != "restore" {
			return fiber.NewError(fiber.StatusBadRequest, "kind must be drill or restore")
		}
		list, err := d.Backups.ListRuns(c.Context(), kind, limit, offset)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Post("/backups/drills", guard, idempotentCreate(d), func(c fiber.Ctx) error {
		type drillInput struct {
			BackupID *uuid.UUID `json:"backup_id"`
		}
		in := drillInput{}
		if len(c.Body()) > 0 {
			var err error
			if in, err = bindBody[drillInput](c); err != nil {
				return err
			}
		}
		r, err := d.Backups.Drill(c.Context(), userID(c), in.BackupID)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, r)
	})
	adm.Get("/backups/drills/:id", guard, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		r, err := d.Backups.GetRun(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, r)
	})
	adm.Get("/backups/:id", guard, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		b, err := d.Backups.Get(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, b)
	})
	adm.Delete("/backups/:id", guard, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		if err := d.Backups.Delete(c.Context(), id); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	// The file holds everyone's password hashes.
	adm.Get("/backups/:id/download", guard, requireSecondStep(d), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		b, file, err := d.Backups.Open(c.Context(), id)
		if errors.Is(err, backups.ErrExpired) {
			return fiber.NewError(fiber.StatusGone, "backup file has expired")
		}
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "application/octet-stream")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="cms-backup-`+b.CreatedAt.UTC().Format("20060102T150405Z")+`.dump"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set("X-Content-Type-Options", "nosniff")
		return c.SendStream(file, int(b.SizeBytes))
	})
	adm.Get("/backups/:id/restore-preview", guard, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		p, err := d.Backups.Preview(c.Context(), id)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, p)
	})
	adm.Post("/backups/:id/restore", guard, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		// A restore brings back the backup's site settings, Require approval
		// included, so like turning that setting off it is a person's act at
		// the admin: a token or an agent gets 403
		// (https://github.com/sillcms/sill/issues/433).
		if _, err := sessionCookieUser(c); err != nil {
			return err
		}
		type restoreInput struct {
			Confirm string `json:"confirm"`
			Force   bool   `json:"force"`
		}
		in, err := bindBody[restoreInput](c)
		if err != nil {
			return err
		}
		r, err := d.Backups.Restore(c.Context(), userID(c), id, in.Confirm, in.Force)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusAccepted, r)
	})
}

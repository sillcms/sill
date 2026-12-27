package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/audit"
	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/idempotency"
)

const auditExportLimit = 10000

type auditNoteKey struct{}

type auditNote struct {
	Action     string
	ObjectID   string
	ObjectName string
	Changes    int
	Skip       bool
	// DraftID names the draft that was saved.
	DraftID *uuid.UUID
	// Actor is who a route outside the admin group answered.
	Actor *auth.User
}

// noteAudit adds what the handler knows and the route cannot read from its
// template: a created id, the name read before a delete, a bulk count, or the
// operation when one route performs more than one.
func noteAudit(c fiber.Ctx, note auditNote) {
	old := fiber.Locals[auditNote](c, auditNoteKey{})
	if note.Action == "" {
		note.Action = old.Action
	}
	if note.ObjectID == "" {
		note.ObjectID = old.ObjectID
	}
	if note.ObjectName == "" {
		note.ObjectName = old.ObjectName
	}
	if note.Changes == 0 {
		note.Changes = old.Changes
	}
	if note.Actor == nil {
		note.Actor = old.Actor
	}
	fiber.Locals(c, auditNoteKey{}, note)
}

// auditWrites records a successful write after its handler has answered.
func auditWrites(store *audit.Store) fiber.Handler {
	return func(c fiber.Ctx) error {
		if store == nil || c.Method() == fiber.MethodGet || c.Method() == fiber.MethodHead || c.Method() == fiber.MethodOptions {
			return c.Next()
		}
		if err := c.Next(); err != nil {
			return err
		}
		status := c.Response().StatusCode()
		if status < 200 || status >= 300 || idempotency.Replayed(c) {
			return nil
		}
		route, ok := auditRoutes[c.Method()+" "+c.Route().Path]
		if !ok || route.exclude != "" {
			return nil
		}
		note := fiber.Locals[auditNote](c, auditNoteKey{})
		u, ok := auth.UserFromContext(c)
		if !ok {
			u = note.Actor
		}
		if u == nil || note.Skip {
			return nil
		}
		action := note.Action
		if action == "" {
			action = route.action
		}
		objectID := note.ObjectID
		if objectID == "" {
			objectID = route.objectID
		}
		if objectID == "" && route.objectParam != "" {
			objectID = c.Params(route.objectParam)
			// The routes also take an id without hyphens or in capitals. An app's
			// id is any text.
			if id, err := uuid.Parse(objectID); err == nil && route.kind != "oauth_grant" {
				objectID = id.String()
			}
		}
		objectName := note.ObjectName
		if objectID == "" && route.kind == "user" {
			objectID = u.ID.String()
			objectName = u.Name
		}
		recordWrite(c, store, u, audit.Input{
			Action:        action,
			ObjectKind:    route.kind,
			ObjectID:      objectID,
			ObjectName:    objectName,
			Changes:       note.Changes,
			CoalesceDraft: route.coalesceDraft,
			DraftID:       note.DraftID,
		})
		return nil
	}
}

// recordWrite adds who u is and how they came in. The insert gets a short
// context the finished request cannot cancel; its failure is logged and never
// changes the answer.
func recordWrite(c fiber.Ctx, store *audit.Store, u *auth.User, in audit.Input) {
	in.UserID, in.ImpersonatorID, in.Via = u.ID, deploy.ImpersonatorFrom(c.Context()), audit.ViaAdmin
	if u.APITokenID != nil {
		in.Via, in.TokenID, in.TokenName = audit.ViaAPIToken, u.APITokenID, u.Agent
	} else if u.OAuthFamilyID != nil {
		in.Via, in.TokenID, in.TokenName = audit.ViaConnectedApp, u.OAuthFamilyID, u.Agent
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 2*time.Second)
	defer cancel()
	if err := store.Record(ctx, in); err != nil {
		slog.ErrorContext(ctx, "audit record failed", "event", "audit.record_failed", "err", err)
	}
}

func registerAuditRoutes(adm fiber.Router, d Deps) {
	read := auth.Require(auth.CapAuditRead)
	adm.Get("/audit-log/export", read, func(c fiber.Ctx) error {
		filter, err := auditFilter(c)
		if err != nil {
			return err
		}
		rows, _, err := d.Audit.List(c.Context(), filter, nil, auditExportLimit)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		for i := range rows {
			rows[i] = auditRowFor(u, rows[i])
		}
		body, err := auditCSV(rows)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="audit-log.csv"`)
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Send(body)
	})
	adm.Get("/audit-log", read, func(c fiber.Ctx) error {
		filter, err := auditFilter(c)
		if err != nil {
			return err
		}
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		var cursor *audit.Cursor
		if raw := c.Query("cursor"); raw != "" {
			var parsed db.Cursor
			if err := parsed.UnmarshalText([]byte(raw)); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "invalid cursor")
			}
			cursor = &parsed
		}
		rows, next, err := d.Audit.List(c.Context(), filter, cursor, limit)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		for i := range rows {
			rows[i] = auditRowFor(u, rows[i])
		}
		nextCursor := ""
		if next != nil {
			encoded, _ := next.MarshalText()
			nextCursor = string(encoded)
		}
		return c.JSON(fiber.Map{"data": rows, "next_cursor": nextCursor, "export_limit": auditExportLimit})
	})
}

// seesNames follows deploy history's rule: a caller who can open neither the
// people directory nor entries receives no names, of people, their tokens or
// what they changed.
func seesNames(u *auth.User) bool {
	return u.Has(auth.CapUsersManage) || u.Has(auth.CapEntriesRead)
}

func auditRowFor(u *auth.User, row audit.Row) audit.Row {
	if !seesNames(u) {
		row.Actor, row.Impersonator, row.TokenName, row.ObjectName = nil, nil, "", ""
	}
	return row
}

func auditFilter(c fiber.Ctx) (audit.Filter, error) {
	var f audit.Filter
	person := c.Query("user")
	if person == "" {
		person = c.Query("person")
	}
	if person != "" {
		id, err := uuid.Parse(person)
		if err != nil {
			return f, fiber.NewError(fiber.StatusBadRequest, "user must be a UUID")
		}
		f.UserID = &id
	}
	f.Action = c.Query("action")
	f.Kind = c.Query("kind")
	f.Item = c.Query("item")
	u, _ := auth.UserFromContext(c)
	f.HideNames = !seesNames(u)
	for _, bound := range []struct {
		name string
		dst  **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if raw := c.Query(bound.name); raw != "" {
			at, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return f, fiber.NewError(fiber.StatusBadRequest, bound.name+" must be an RFC 3339 time such as 2026-01-31T00:00:00Z")
			}
			*bound.dst = &at
		}
	}
	return f, nil
}

func auditCSV(rows []audit.Row) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	out := [][]string{{"time", "actor", "impersonator", "impersonated", "via", "token_id", "token_name", "action", "object_kind", "object_id", "object_name", "changes", "actor_id", "impersonator_id"}}
	for _, row := range rows {
		actor, impersonator := "", ""
		actorID, impersonatorID := "", ""
		if row.Actor != nil {
			actor = row.Actor.Name
			actorID = row.Actor.ID.String()
		}
		if row.Impersonator != nil {
			impersonator = row.Impersonator.Name
			impersonatorID = row.Impersonator.ID.String()
		}
		tokenID := ""
		if row.TokenID != nil {
			tokenID = row.TokenID.String()
		}
		cells := []string{row.CreatedAt.UTC().Format(time.RFC3339), actor, impersonator, strconv.FormatBool(row.Impersonated), row.Via, tokenID, row.TokenName,
			row.Action, row.ObjectKind, row.ObjectID, row.ObjectName, jsonNumber(row.Changes), actorID, impersonatorID}
		for i := range cells {
			cells[i] = csvText(cells[i])
		}
		out = append(out, cells)
	}
	err := w.WriteAll(out)
	return buf.Bytes(), err
}

func jsonNumber(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

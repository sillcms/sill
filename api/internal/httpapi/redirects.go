package httpapi

import (
	"bytes"
	"encoding/csv"
	"net/url"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/redirects"
)

func noteRedirectImport(c fiber.Ctx, results []redirects.RowResult, dryRun bool) {
	if dryRun {
		noteAudit(c, auditNote{Skip: true})
		return
	}
	created := 0
	for _, result := range results {
		if result.Result == redirects.RowCreated {
			created++
		}
	}
	noteAudit(c, auditNote{Changes: created, Skip: created == 0})
}

func registerRedirectRoutes(adm fiber.Router, d Deps) {
	adm.Get("/redirects", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, offset, err := listPage(c)
		if err != nil {
			return err
		}
		f := redirects.Filter{Query: c.Query("q"), Match: c.Query("match"), Limit: limit, Offset: offset}
		if raw := c.Query("type"); raw != "" {
			if f.Status, err = strconv.Atoi(raw); err != nil {
				return fiber.NewError(fiber.StatusBadRequest, "type must be an integer")
			}
		}
		list, totals, err := d.Redirects.ListPage(c.Context(), f)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list, "totals": totals})
	})
	adm.Get("/redirects/suggestions", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		limit, err := listLimit(c)
		if err != nil {
			return err
		}
		list, err := d.Redirects.Suggestions(c.Context(), limit)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"data": list})
	})
	adm.Get("/redirects/export", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		var buf bytes.Buffer
		if err := d.Redirects.WriteCSV(c.Context(), &buf); err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="redirects.csv"`)
		return c.Send(buf.Bytes())
	})
	adm.Post("/redirects", auth.Require(auth.CapRedirectsManage), idempotentCreate(d), func(c fiber.Ctx) error {
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		saved, err := d.Redirects.Create(c.Context(), in, currentUserID(c))
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: saved.Redirect.ID.String(), ObjectName: saved.Redirect.SourcePath})
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": saved.Redirect, "check": redirectTestFor(c, saved.Check)})
	})
	adm.Post("/redirects/test", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		in, err := bindBody[redirects.TestInput](c)
		if err != nil {
			return err
		}
		res, err := d.Redirects.Test(c.Context(), in)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, redirectTestFor(c, res))
	})
	adm.Post("/redirects/import", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		rows, err := redirects.ParseCSV(bytes.NewReader(c.Body()))
		if err != nil {
			return err
		}
		dryRun := c.Query("dry_run") == "true"
		results, err := d.Redirects.Import(c.Context(), rows, currentUserID(c), dryRun)
		if err != nil {
			return err
		}
		noteRedirectImport(c, results, dryRun)
		return sendData(c, fiber.StatusOK, results)
	})
	adm.Post("/redirects/bulk", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		type bulkInput struct {
			Redirects []redirects.Input `json:"redirects"`
			DryRun    bool              `json:"dry_run"`
		}
		in, err := bindBody[bulkInput](c)
		if err != nil {
			return err
		}
		results, err := d.Redirects.Import(c.Context(), in.Redirects, currentUserID(c), in.DryRun)
		if err != nil {
			return err
		}
		noteRedirectImport(c, results, in.DryRun)
		return sendData(c, fiber.StatusOK, results)
	})
	adm.Put("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		in, err := bindBody[redirects.Input](c)
		if err != nil {
			return err
		}
		saved, err := d.Redirects.Update(c.Context(), id, in)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: saved.Redirect.ID.String(), ObjectName: saved.Redirect.SourcePath})
		return c.JSON(fiber.Map{"data": saved.Redirect, "check": redirectTestFor(c, saved.Check)})
	})
	adm.Delete("/redirects/:id", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		deleted, err := d.Redirects.Delete(c.Context(), id)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: deleted.ID.String(), ObjectName: deleted.SourcePath})
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Get("/redirects/counts", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		counts, err := d.Redirects.Counts(c.Context())
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, counts)
	})
	adm.Get("/not-found", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		f, err := notFoundFilter(c)
		if err != nil {
			return err
		}
		if f.Limit, f.Offset, err = listPage(c); err != nil {
			return err
		}
		list, err := d.Redirects.ListNotFound(c.Context(), f)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, list)
	})
	adm.Get("/not-found/export", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		f, err := notFoundFilter(c)
		if err != nil {
			return err
		}
		list, err := d.Redirects.ExportNotFound(c.Context(), f)
		if err != nil {
			return err
		}
		body, err := notFoundCSV(list)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition, `attachment; filename="not-found.csv"`)
		return c.Send(body)
	})
	adm.Post("/not-found/seen", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		if err := d.Redirects.MarkNotFoundSeen(c.Context()); err != nil {
			return err
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	adm.Post("/not-found/ignore", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		in, err := bindBody[notFoundPathsInput](c)
		if err != nil {
			return err
		}
		n, err := d.Redirects.IgnoreNotFoundPaths(c.Context(), in.Paths)
		if err != nil {
			return err
		}
		return sendData(c, fiber.StatusOK, fiber.Map{"ignored": n})
	})
	adm.Post("/not-found/:path/ignore", auth.Require(auth.CapRedirectsManage), func(c fiber.Ctx) error {
		path, err := url.PathUnescape(c.Params("path"))
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "invalid path")
		}
		if err := d.Redirects.IgnoreNotFound(c.Context(), path); err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: path})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

// redirectTestFor returns res with only the entries the caller may know about: a
// published one is on the site for anyone, and any other takes the capabilities
// that open every entry in the admin API.
func redirectTestFor(c fiber.Ctx, res redirects.TestResult) redirects.TestResult {
	if u, ok := auth.UserFromContext(c); ok && u.Has(auth.CapEntriesRead) && u.Has(auth.CapEntriesEditAny) {
		return res
	}
	for _, entry := range []**redirects.TargetEntry{&res.SourceEntry, &res.TargetEntry} {
		if *entry != nil && !(*entry).Published {
			*entry = nil
		}
	}
	return res
}

type notFoundPathsInput struct {
	Paths []string `json:"paths"`
}

// notFoundFilter reads the not-found list filters. from and to are UTC dates
// (YYYY-MM-DD) bounding last_seen, both inclusive.
func notFoundFilter(c fiber.Ctx) (redirects.NotFoundFilter, error) {
	f := redirects.NotFoundFilter{Q: c.Query("q")}
	if raw := c.Query("min_hits"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return f, fiber.NewError(fiber.StatusBadRequest, "min_hits must be a non-negative integer")
		}
		f.MinHits = n
	}
	for _, flag := range []struct {
		name string
		dst  *bool
	}{{"new", &f.New}, {"ignored", &f.Ignored}, {"bots", &f.Bots}} {
		if raw := c.Query(flag.name); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				return f, fiber.NewError(fiber.StatusBadRequest, flag.name+" must be true or false")
			}
			*flag.dst = v
		}
	}
	for _, date := range []struct {
		name string
		dst  *time.Time
		add  time.Duration
	}{{"from", &f.From, 0}, {"to", &f.To, 24 * time.Hour}} {
		if raw := c.Query(date.name); raw != "" {
			day, err := time.Parse(time.DateOnly, raw)
			if err != nil {
				return f, fiber.NewError(fiber.StatusBadRequest, date.name+" must be a date (YYYY-MM-DD)")
			}
			*date.dst = day.Add(date.add)
		}
	}
	return f, nil
}

func notFoundCSV(list []redirects.NotFound) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"path", "hits", "hits_30d", "first_seen", "last_seen", "referrer", "bot", "ignored_at", "seen_at"})
	for _, nf := range list {
		_ = w.Write([]string{
			csvPlainText(nf.Path), strconv.FormatInt(nf.Hits, 10), strconv.FormatInt(nf.Hits30d, 10),
			nf.FirstSeen.UTC().Format(time.RFC3339), nf.LastSeen.UTC().Format(time.RFC3339),
			csvPlainText(nf.Referrer), strconv.FormatBool(nf.Bot), csvTime(nf.IgnoredAt), csvTime(nf.SeenAt),
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func csvTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func currentUserID(c fiber.Ctx) *uuid.UUID {
	u, ok := auth.UserFromContext(c)
	if !ok {
		return nil
	}
	return &u.ID
}

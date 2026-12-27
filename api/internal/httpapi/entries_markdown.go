package httpapi

import (
	"errors"
	"io"
	"strconv"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
)

// skippedCountHeader counts the entries an export left out. Their ids are only
// in the zip: a hundred of them could pass the 4 KB of headers many proxies take.
const skippedCountHeader = "X-Skipped-Count"

// The exports one user may ask for a minute. Each block is parsed again to
// check it, so an entry with the largest body takes about 0.5 s of processor
// time and a zip can hold 100 of them.
const (
	entryExportRate = 60
	zipExportRate   = 6
)

func registerEntryMarkdownRoutes(adm fiber.Router, d Deps, saveLimit fiber.Handler) {
	const tooMany = "too many exports, try again in a minute"
	limitExports := limitBy(newRateLimiter(entryExportRate), byUser, tooMany)
	limitZips := limitBy(newRateLimiter(zipExportRate), byUser, tooMany)
	// Exports and imports can take much processor time, so each user gets one of
	// each at a time. Both export routes share a place.
	oneExport := onePerUser("another export of yours is still running: wait for it to finish")
	oneImport := onePerUser("another import of yours is still running: wait for it to finish")
	adm.Get("/entries/:id/export", auth.Require(auth.CapEntriesRead), limitExports, oneExport, func(c fiber.Ctx) error {
		id, err := uuidParam(c, "id")
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, file, err := d.Store.ExportMarkdown(c.Context(), id, u)
		if err != nil {
			return err
		}
		return sendDownload(c, content.MarkdownFileName(e), "text/markdown; charset=utf-8", file)
	})
	adm.Post("/entries/export", auth.Require(auth.CapEntriesRead), limitZips, oneExport, func(c fiber.Ctx) error {
		type exportInput struct {
			IDs []uuid.UUID `json:"ids"`
		}
		in, err := bindBody[exportInput](c)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		file, skipped, err := d.Store.ExportMarkdownZip(c.Context(), in.IDs, u)
		if errors.Is(err, content.ErrMarkdownZipTooLarge) {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, content.ErrMarkdownZipTooLarge.Error())
		}
		if err != nil {
			return err
		}
		if len(skipped) > 0 {
			c.Set(skippedCountHeader, strconv.Itoa(len(skipped)))
		}
		return sendDownload(c, "entries.zip", "application/zip", file)
	})
	adm.Post("/entries/import", auth.Require(auth.CapEntriesCreate), receiveUpload(d), saveLimit, oneImport, func(c fiber.Ctx) error {
		file, err := c.FormFile("file")
		if err != nil {
			return fiber.NewError(fiber.StatusBadRequest, "file is required")
		}
		if file.Size > content.MaxMarkdownFile {
			return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
		}
		in, err := file.Open()
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		data, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		e, notes, err := d.Store.ImportMarkdown(c.Context(), file.Filename, data, u)
		if err != nil {
			return err
		}
		if notes == nil {
			notes = []string{}
		}
		noteAudit(c, auditNote{ObjectID: e.ID.String(), ObjectName: e.Title})
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{"data": e.ForReader(u), "notes": notes})
	})
}

// onePerUser answers 409 with msg while another request of the same user is
// still in the handlers after it. The places are counted per API process.
func onePerUser(msg string) fiber.Handler {
	var busy sync.Map
	return func(c fiber.Ctx) error {
		user := byUser(c)
		if _, taken := busy.LoadOrStore(user, true); taken {
			return fiber.NewError(fiber.StatusConflict, msg)
		}
		// The work goes on when the client stops waiting, so the place is
		// taken until it ends.
		defer busy.Delete(user)
		return c.Next()
	}
}

// sendDownload sends file under a name that needs no quoting.
func sendDownload(c fiber.Ctx, name, contentType string, file []byte) error {
	c.Set(fiber.HeaderContentType, contentType)
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`"`)
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(file)
}

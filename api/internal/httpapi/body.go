package httpapi

import (
	"errors"
	"io"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"gocms/api/internal/content"
	"gocms/api/internal/emailsettings"
)

// MaxRequestBody is the most bytes a request may send to any route but the
// ones in uploadRoutes and the webhooks of mail providers. An entry save is the
// largest ordinary request, so it leaves room for the rest of the entry around a
// full-size body.
const MaxRequestBody = content.MaxBodyBytes + 1<<20

const (
	// requestReadTimeout covers the head and body of a request. An upload gets
	// longer, once its caller is allowed to make it.
	requestReadTimeout = 60 * time.Second
	// minUploadRate is the slowest upload, in bytes per second, that still
	// fits in the read deadline.
	minUploadRate = 32 << 10
	// maxMailReport is the most bytes of a mail provider's report, which anybody
	// can send. A report has the subject and the addresses of a mail, not its text.
	maxMailReport = 64 << 10
	// formOverhead is room for the form around an uploaded file.
	formOverhead = 64 << 10
	// refusedUploadDrain is how much of a refused upload is read and thrown
	// away. A browser that is still sending when the connection closes reports
	// a network error instead of the refusal.
	refusedUploadDrain = 64 << 20
)

// uploadRoutes names the routes that take a file, and so a body over
// MaxRequestBody. Each one runs receiveUpload after its permission check.
var uploadRoutes = []struct {
	method, path string
	maxFile      func(Deps) int64
}{
	{fiber.MethodPost, "/api/v1/admin/media", func(d Deps) int64 { return d.MediaMaxBytes }},
	{fiber.MethodPut, "/api/v1/admin/media/:id/file", func(d Deps) int64 { return d.MediaMaxBytes }},
	{fiber.MethodPost, "/api/v1/admin/imports/wordpress/wxr", importMaxBytes},
	{fiber.MethodPost, "/api/v1/admin/entries/import", func(Deps) int64 { return content.MaxMarkdownFile }},
}

// uploadLimit is the most bytes the body of an upload to c's route may have;
// ok is false on every other route.
func uploadLimit(c fiber.Ctx, d Deps) (limit int, ok bool) {
	for _, r := range uploadRoutes {
		if c.Method() == r.method && fiber.RoutePatternMatch(c.Path(), r.path) {
			return int(r.maxFile(d)) + formOverhead, true
		}
	}
	return 0, false
}

// admitBodyHeaders refuses an ordinary request whose head already says that
// its body is too large. An upload's size waits for receiveUpload, after the
// route's permission check.
func admitBodyHeaders(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		if _, ok := uploadLimit(c, d); ok {
			return c.Next()
		}
		if c.Request().Header.ContentLength() > ordinaryBodyLimit(c) {
			return errBodyTooLarge
		}
		return c.Next()
	}
}

// admitBody reads the body of an ordinary request before its route runs, so no
// later step waits on a slow client. An upload's body is left on the connection
// for receiveUpload, which also applies the restore fence.
func admitBody(d Deps) fiber.Handler {
	fence := restoreFence(d.Backups)
	return func(c fiber.Ctx) error {
		if _, ok := uploadLimit(c, d); ok {
			return c.Next()
		}
		if err := bufferBody(c.Request(), ordinaryBodyLimit(c)); err != nil {
			return err
		}
		return fence(c)
	}
}

func ordinaryBodyLimit(c fiber.Ctx) int {
	if strings.HasPrefix(strings.ToLower(c.Path()), emailsettings.WebhookPath) { // routing ignores case
		return maxMailReport
	}
	return MaxRequestBody
}

// bufferBody reads a streamed body into req, up to limit bytes.
func bufferBody(req *fasthttp.Request, limit int) error {
	stream := req.BodyStream()
	if stream == nil {
		return nil
	}
	if req.Header.ContentLength() > limit {
		return errBodyTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(stream, int64(limit)+1))
	if err != nil {
		return errBodyUnreadable
	}
	if len(body) > limit {
		return errBodyTooLarge
	}
	// The stream reports a client that stopped early as a plain end of body.
	if len(body) < req.Header.ContentLength() {
		return errBodyUnreadable
	}
	_ = req.CloseBodyStream() // read to its end; the server still owns the connection
	req.SwapBody(body)
	return nil
}

var (
	errBodyTooLarge   = fiber.NewError(fiber.StatusRequestEntityTooLarge, "the request body is too large")
	errBodyUnreadable = fiber.NewError(fiber.StatusBadRequest, "the request body could not be read")
)

// receiveUpload reads the multipart form of a route in uploadRoutes. It goes
// after the route's permission check and before anything that reads the body.
// The restore fence comes last: a restore waits for the writes it admitted,
// and must not wait for a slow upload.
func receiveUpload(d Deps) fiber.Handler {
	fence := restoreFence(d.Backups)
	return func(c fiber.Ctx) error {
		limit, ok := uploadLimit(c, d)
		if !ok {
			return errors.New("receiveUpload on a route that is not in uploadRoutes")
		}
		req := c.Request()
		// The limit counts decoded bytes, so an encoded upload could send far
		// more than it. Neither the admin nor the sill command encodes one.
		// ContentEncoding returns only the first header, which may be empty.
		if len(req.Header.PeekAll(fiber.HeaderContentEncoding)) > 0 {
			return fiber.NewError(fiber.StatusUnsupportedMediaType, "send the upload without Content-Encoding")
		}
		if err := c.RequestCtx().SetReadDeadline(time.Now().Add(uploadReadTimeout(limit))); err != nil {
			return err
		}
		if req.Header.ContentLength() > limit {
			return refuseLargeUpload(req)
		}
		if _, err := req.MultipartFormWithLimit(limit); errors.Is(err, fasthttp.ErrBodyTooLarge) {
			return refuseLargeUpload(req)
		} else if errors.Is(err, fasthttp.ErrNoMultipartForm) {
			return fiber.NewError(fiber.StatusBadRequest, "file is required")
		} else if err != nil {
			return errBodyUnreadable
		}
		// The idempotency check hashes c.Body(), which rebuilds a parsed form
		// only when no raw body is left beside it.
		_ = req.CloseBodyStream()
		req.SwapBody(nil)
		return fence(c)
	}
}

func uploadReadTimeout(limit int) time.Duration {
	return max(requestReadTimeout, time.Duration(limit/minUploadRate)*time.Second)
}

func refuseLargeUpload(req *fasthttp.Request) error {
	if stream := req.BodyStream(); stream != nil && req.Header.ContentLength() <= refusedUploadDrain {
		_, _ = io.CopyN(io.Discard, stream, refusedUploadDrain) // the refusal stands however this ends
	}
	return fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large")
}

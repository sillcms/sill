package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
	"gocms/api/internal/webhooks"
)

// TestProblemBodiesPerPackage pins the exact response bytes for every domain
// package's error kinds.
func TestProblemBodiesPerPackage(t *testing.T) {
	body := func(status int, title, detail, code, field string) string {
		errs := ""
		if field != "" {
			errs = fmt.Sprintf(`,"errors":[{"field":"%s","message":"%s"}]`, field, detail)
		}
		return fmt.Sprintf(`{"type":"about:blank","title":"%s","status":%d,"detail":"%s","error":"%s","instance":"/fail","code":"%s","request_id":"pin-1"%s}`,
			title, status, detail, detail, code, errs)
	}
	invalid := func(detail, field string) string {
		return body(422, "Unprocessable Entity", detail, "validation", field)
	}
	notFound := body(404, "Not Found", "not found", "not_found", "")
	conflict := func(detail string) string { return body(409, "Conflict", detail, "conflict", "") }
	forbidden := body(403, "Forbidden", "forbidden", "forbidden", "")

	tests := []struct {
		name string
		err  error
		want string
	}{
		{"content validation", content.ValidationError{Msg: "title is required", Field: "title"}, invalid("title is required", "title")},
		{"content validation no field", content.ValidationError{Msg: "body is invalid"}, invalid("body is invalid", "")},
		{"redirects validation", redirects.ValidationError{Msg: "status is invalid", Field: "status"}, invalid("status is invalid", "status")},
		{"menus validation", menus.ValidationError{Msg: "invalid menu"}, invalid("invalid menu", "")},
		{"terms validation", terms.ValidationError{Msg: "slug is required", Field: "slug"}, invalid("slug is required", "slug")},
		{"auth validation", auth.ValidationError{Msg: "role is invalid", Field: "role"}, invalid("role is invalid", "role")},
		{"media validation", media.ValidationError{Msg: "file is too large", Field: "file"}, invalid("file is too large", "file")},
		{"settings validation", settings.ValidationError{Msg: "unknown language", Field: "languages"}, invalid("unknown language", "languages")},
		{"webhooks validation", webhooks.ValidationError{Msg: "url is required", Field: "url"}, invalid("url is required", "url")},
		{"deploy validation", deploy.ValidationError{Msg: "runs must be publish or manual", Field: "runs"}, invalid("runs must be publish or manual", "runs")},
		{"content block validation", content.ValidationError{Msg: "body[1]: video url must be an absolute https URL", Field: "body", Path: "body[1].url", BlockType: "video"},
			`{"type":"about:blank","title":"Unprocessable Entity","status":422,"detail":"body[1]: video url must be an absolute https URL","error":"body[1]: video url must be an absolute https URL","instance":"/fail","code":"validation","request_id":"pin-1","errors":[{"field":"body","message":"body[1]: video url must be an absolute https URL","path":"body[1].url","block_type":"video"}]}`},
		{"wrapped validation", fmt.Errorf("save: %w", terms.ValidationError{Msg: "name is required", Field: "name"}), invalid("name is required", "name")},

		{"content not found", content.ErrNotFound, notFound},
		{"auth not found", auth.ErrNotFound, notFound},
		{"redirects not found", redirects.ErrNotFound, notFound},
		{"media not found", media.ErrNotFound, notFound},
		{"menus not found", menus.ErrNotFound, notFound},
		{"terms not found", terms.ErrNotFound, notFound},
		{"webhooks not found", webhooks.ErrNotFound, notFound},
		{"deploy hook not found", deploy.ErrHookNotFound, notFound},
		{"wrapped not found", fmt.Errorf("load: %w", menus.ErrNotFound), notFound},

		{"content conflict", content.ErrConflict, conflict("an entry with this type, language and slug already exists")},
		{"auth conflict", auth.ErrConflict, conflict("already exists")},
		{"redirects conflict", redirects.ErrConflict, conflict("a redirect with this source path already exists")},
		{"menus conflict", menus.ErrConflict, conflict("a menu with this location and language already exists")},
		{"terms conflict", terms.ErrConflict, conflict("a term with this taxonomy, language and slug already exists")},
		{"wrapped conflict", fmt.Errorf("create: %w", terms.ErrConflict), conflict("create: a term with this taxonomy, language and slug already exists")},
		{"deploy hook disabled", deploy.ErrHookDisabled, conflict("deploy hook is disabled")},

		{"content forbidden", content.ErrForbidden, forbidden},
		{"media forbidden", media.ErrForbidden, forbidden},
		{"missing capability", auth.MissingCapabilityError{Capability: auth.CapMenusManage},
			`{"type":"about:blank","title":"Forbidden","status":403,"detail":"forbidden","error":"forbidden","instance":"/fail","code":"forbidden","request_id":"pin-1","required_capability":"menus:manage"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
			app.Use(requestIDMiddleware)
			app.Get("/fail", func(c fiber.Ctx) error { return tc.err })
			req := httptest.NewRequest(http.MethodGet, "/fail", nil)
			req.Header.Set(fiber.HeaderXRequestID, "pin-1")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if string(raw) != tc.want {
				t.Fatalf("body =\n%s\nwant\n%s", raw, tc.want)
			}
		})
	}
}

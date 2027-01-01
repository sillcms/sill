package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/logging"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
)

func TestErrorHandlerProblemDetails(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantDetail string
		wantCode   string
		wantField  string
	}{
		{"fiber bad request", fiber.NewError(fiber.StatusBadRequest, "invalid JSON body"), fiber.StatusBadRequest, "invalid JSON body", "validation", ""},
		{"fiber too large", fiber.NewError(fiber.StatusRequestEntityTooLarge, "file is too large"), fiber.StatusRequestEntityTooLarge, "file is too large", "too_large", ""},
		{"content validation", content.ValidationError{Msg: "title is required", Field: "title"}, fiber.StatusUnprocessableEntity, "title is required", "validation", "title"},
		{"redirect validation", redirects.ValidationError{Msg: "target must be a site path or an absolute http(s) URL", Field: "target"}, fiber.StatusUnprocessableEntity, "target must be a site path or an absolute http(s) URL", "validation", "target"},
		{"menu validation", menus.ValidationError{Msg: "name is required", Field: "name"}, fiber.StatusUnprocessableEntity, "name is required", "validation", "name"},
		{"term validation", terms.ValidationError{Msg: "slug must be lowercase letters, digits and single dashes", Field: "slug"}, fiber.StatusUnprocessableEntity, "slug must be lowercase letters, digits and single dashes", "validation", "slug"},
		{"auth validation", auth.ValidationError{Msg: "email must be a valid email address", Field: "email"}, fiber.StatusUnprocessableEntity, "email must be a valid email address", "validation", "email"},
		{"media validation", media.ValidationError{Msg: "unsupported file type", Field: "file"}, fiber.StatusUnprocessableEntity, "unsupported file type", "validation", "file"},
		{"not found", content.ErrNotFound, fiber.StatusNotFound, "not found", "not_found", ""},
		{"forbidden", content.ErrForbidden, fiber.StatusForbidden, "forbidden", "forbidden", ""},
		{"conflict", content.ErrConflict, fiber.StatusConflict, "an entry with this type, language and slug already exists", "conflict", ""},
		{"unauthorized", auth.ErrInvalidToken, fiber.StatusUnauthorized, "unauthorized", "unauthorized", ""},
		{"unsettled media replace", &media.UnsettledReplaceError{Kept: "pending/replace/secret.png", Err: errors.New("secret sqlstate failure")}, fiber.StatusInternalServerError,
			"The file may or may not have been replaced: the server could not check. It checks again within about an hour, and puts the old file back if the new one was not saved. You can also replace the file again now.", "internal", ""},
		{"unknown error", errors.New("secret sqlstate failure"), fiber.StatusInternalServerError, "internal error", "internal", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
			app.Use(requestIDMiddleware)
			app.Get("/fail", func(c fiber.Ctx) error { return tc.err })

			req := httptest.NewRequest(http.MethodGet, "/fail?x=1", nil)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}

			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d body %s, want %d", resp.StatusCode, raw, tc.wantStatus)
			}
			if got := resp.Header.Get(fiber.HeaderContentType); got != "application/problem+json" {
				t.Fatalf("content type = %q, want application/problem+json", got)
			}
			var problem problemDetails
			if err := json.Unmarshal(raw, &problem); err != nil {
				t.Fatalf("problem response is not JSON: %v (%s)", err, raw)
			}
			if problem.Type != "about:blank" {
				t.Errorf("type = %q, want about:blank", problem.Type)
			}
			if problem.Title != http.StatusText(tc.wantStatus) {
				t.Errorf("title = %q, want %q", problem.Title, http.StatusText(tc.wantStatus))
			}
			if problem.Status != tc.wantStatus {
				t.Errorf("problem status = %d, want %d", problem.Status, tc.wantStatus)
			}
			if problem.Detail != tc.wantDetail {
				t.Errorf("detail = %q, want %q", problem.Detail, tc.wantDetail)
			}
			if problem.Error != problem.Detail {
				t.Errorf("error = %q, want the detail %q", problem.Error, problem.Detail)
			}
			if problem.Instance != "/fail" {
				t.Errorf("instance = %q, want /fail", problem.Instance)
			}
			if problem.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", problem.Code, tc.wantCode)
			}
			if problem.RequestID == "" || problem.RequestID != resp.Header.Get(fiber.HeaderXRequestID) {
				t.Errorf("request_id = %q, header = %q", problem.RequestID, resp.Header.Get(fiber.HeaderXRequestID))
			}
			if tc.wantField == "" {
				if len(problem.Errors) != 0 {
					t.Errorf("errors = %+v, want none", problem.Errors)
				}
			} else if len(problem.Errors) != 1 || problem.Errors[0].Field != tc.wantField || problem.Errors[0].Message != tc.wantDetail {
				t.Errorf("errors = %+v, want field %q with message %q", problem.Errors, tc.wantField, tc.wantDetail)
			}
			if tc.name == "unknown error" && strings.Contains(string(raw), "secret sqlstate failure") {
				t.Errorf("unknown error text reached body: %s", raw)
			}
		})
	}
}

func TestValidationErrorWithoutFieldOmitsErrorsMember(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	app.Use(requestIDMiddleware)
	app.Get("/fail", func(c fiber.Ctx) error {
		return menus.ValidationError{Msg: "exactly one of entry_id and url must be set"}
	})

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/fail", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if strings.Contains(string(raw), `"errors"`) {
		t.Fatalf("errors member present for a validation error without a field: %s", raw)
	}
}

func TestRequestIDOnSuccessAndValidation(t *testing.T) {
	valid64 := strings.Repeat("a", 64)
	tests := []struct {
		name     string
		incoming string
		wantSame bool
	}{
		{"absent", "", false},
		{"safe token", "client-request-1", true},
		{"64 characters", valid64, true},
		{"65 characters", valid64 + "a", false},
		{"space", "not a token", false},
		{"non-ascii", "request-é", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := New(Deps{})
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			if tc.incoming != "" {
				req.Header.Set(fiber.HeaderXRequestID, tc.incoming)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			got := resp.Header.Get(fiber.HeaderXRequestID)
			if tc.wantSame {
				if got != tc.incoming {
					t.Fatalf("request id = %q, want incoming %q", got, tc.incoming)
				}
				return
			}
			if got == tc.incoming {
				t.Fatalf("unsafe request id %q was reused", got)
			}
			if _, err := uuid.Parse(got); err != nil {
				t.Fatalf("generated request id %q is not a UUID: %v", got, err)
			}
		})
	}
}

func TestAPIErrorUsesProblemDetails(t *testing.T) {
	app := New(Deps{})
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admin/entries", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get(fiber.HeaderContentType); got != "application/problem+json" {
		t.Fatalf("content type = %q, want application/problem+json", got)
	}
	var problem problemDetails
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.Code != "unauthorized" || problem.RequestID != resp.Header.Get(fiber.HeaderXRequestID) {
		t.Fatalf("problem code/request_id = %q/%q, header request id = %q", problem.Code, problem.RequestID, resp.Header.Get(fiber.HeaderXRequestID))
	}
}

func TestRouterErrorsUseProblemDetails(t *testing.T) {
	app := New(Deps{})
	for _, tc := range []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"missing api route", http.MethodGet, "/api/v1/no-such-route", fiber.StatusNotFound},
		{"missing public route", http.MethodGet, "/api/public/v1/no-such-route", fiber.StatusNotFound},
		{"method not allowed", http.MethodPost, "/api/v1/openapi.json", fiber.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			if got := resp.Header.Get(fiber.HeaderContentType); got != "application/problem+json" {
				t.Fatalf("content type = %q, want application/problem+json", got)
			}
			var problem problemDetails
			if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if problem.Status != tc.want || problem.Type != "about:blank" || problem.RequestID == "" {
				t.Fatalf("problem = %+v, want status %d as RFC 9457 with a request id", problem, tc.want)
			}
		})
	}
}

func TestProblemEchoesSafeRequestID(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	app.Use(requestIDMiddleware)
	app.Get("/fail", func(c fiber.Ctx) error { return content.ErrNotFound })
	req := httptest.NewRequest(http.MethodGet, "/fail", nil)
	req.Header.Set(fiber.HeaderXRequestID, "client-request-1")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var problem problemDetails
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if problem.RequestID != "client-request-1" || resp.Header.Get(fiber.HeaderXRequestID) != "client-request-1" {
		t.Fatalf("request_id = %q header = %q, want client-request-1", problem.RequestID, resp.Header.Get(fiber.HeaderXRequestID))
	}
}

func TestInternalErrorLogIncludesRequestID(t *testing.T) {
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	logger := captureSlog(t)
	app.Use(requestIDMiddleware)
	app.Get("/fail", func(c fiber.Ctx) error { return errors.New("secret failure") })
	req := httptest.NewRequest(http.MethodGet, "/fail", nil)
	req.Header.Set(fiber.HeaderXRequestID, "logged-request-1")

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	log := logger.String()
	if !strings.Contains(log, "logged-request-1") || !strings.Contains(log, "secret failure") {
		t.Fatalf("internal error log = %q, want request id and cause", log)
	}
}

func TestCodeForStatusKeepsClientErrorsOutOfInternal(t *testing.T) {
	for status, want := range map[int]string{405: "bad_request", 408: "bad_request", 429: "rate_limited", 431: "bad_request", 500: "internal", 503: "internal"} {
		if got := codeForStatus(status); got != want {
			t.Errorf("codeForStatus(%d) = %q, want %q", status, got, want)
		}
	}
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestRequestLogAndProblemShareGeneratedRequestID(t *testing.T) {
	logs := captureSlog(t)
	app := fiber.New(fiber.Config{ErrorHandler: errorHandler})
	app.Use(requestIDMiddleware)
	app.Use(logging.RequestLogger(logging.RequestLogAll))
	app.Get("/missing", func(c fiber.Ctx) error { return fiber.ErrNotFound })

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/missing", nil))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var problem problemDetails
	if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
		t.Fatalf("decode: %v", err)
	}
	id := resp.Header.Get(fiber.HeaderXRequestID)
	if id == "" || problem.RequestID != id {
		t.Fatalf("problem request_id = %q, header = %q", problem.RequestID, id)
	}
	if !strings.Contains(logs.String(), `"request_id":"`+id+`"`) {
		t.Fatalf("request log %q does not carry request_id %q", logs.String(), id)
	}
}

package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/settings"
	"gocms/api/internal/terms"
	"gocms/api/internal/webhooks"
)

type problemDetails struct {
	Type      string              `json:"type"`
	Title     string              `json:"title"`
	Status    int                 `json:"status"`
	Detail    string              `json:"detail"`
	Error     string              `json:"error"`
	Instance  string              `json:"instance"`
	Code      string              `json:"code"`
	RequestID string              `json:"request_id"`
	Errors    []problemFieldError `json:"errors,omitempty"`
}

type problemFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type errorMapping struct {
	status   int
	detail   string
	code     string
	field    string
	logCause bool
}

// errorHandler maps known errors to status codes and hides everything else.
func errorHandler(c fiber.Ctx, err error) error {
	mapping := mapError(err)
	requestID := ensureRequestID(c)
	if mapping.logCause {
		// Log the cause server-side; never send it to the client.
		slog.ErrorContext(c.Context(), "request failed", "event", "request.failed", "method", c.Method(), "path", c.Path(), "request_id", requestID, "err", err)
	}
	problem := problemDetails{
		Type:      "about:blank",
		Title:     http.StatusText(mapping.status),
		Status:    mapping.status,
		Detail:    mapping.detail,
		Error:     mapping.detail,
		Instance:  c.Path(),
		Code:      mapping.code,
		RequestID: requestID,
	}
	if mapping.field != "" {
		problem.Errors = []problemFieldError{{Field: mapping.field, Message: mapping.detail}}
	}
	return c.Status(mapping.status).JSON(problem, "application/problem+json")
}

func mapError(err error) errorMapping {
	mapping := errorMapping{
		status:   fiber.StatusInternalServerError,
		detail:   "internal error",
		code:     "internal",
		logCause: true,
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		mapping.status, mapping.detail = fe.Code, fe.Message
		mapping.code = codeForStatus(fe.Code)
		mapping.logCause = false
		return mapping
	}
	if detail, field, ok := validationError(err); ok {
		return errorMapping{status: fiber.StatusUnprocessableEntity, detail: detail, code: "validation", field: field}
	}
	switch {
	case errors.Is(err, content.ErrForbidden), errors.Is(err, media.ErrForbidden):
		return errorMapping{status: fiber.StatusForbidden, detail: "forbidden", code: "forbidden"}
	case errors.Is(err, content.ErrNotFound), errors.Is(err, auth.ErrNotFound), errors.Is(err, redirects.ErrNotFound), errors.Is(err, media.ErrNotFound), errors.Is(err, menus.ErrNotFound), errors.Is(err, terms.ErrNotFound), errors.Is(err, webhooks.ErrNotFound):
		return errorMapping{status: fiber.StatusNotFound, detail: "not found", code: "not_found"}
	case errors.Is(err, content.ErrConflict), errors.Is(err, auth.ErrConflict), errors.Is(err, redirects.ErrConflict), errors.Is(err, menus.ErrConflict), errors.Is(err, terms.ErrConflict):
		return errorMapping{status: fiber.StatusConflict, detail: err.Error(), code: "conflict"}
	case errors.Is(err, auth.ErrInvalidToken):
		return errorMapping{status: fiber.StatusUnauthorized, detail: "unauthorized", code: "unauthorized"}
	}
	return mapping
}

func validationError(err error) (string, string, bool) {
	var contentErr content.ValidationError
	if errors.As(err, &contentErr) {
		return contentErr.Msg, contentErr.Field, true
	}
	var redirectErr redirects.ValidationError
	if errors.As(err, &redirectErr) {
		return redirectErr.Msg, redirectErr.Field, true
	}
	var menuErr menus.ValidationError
	if errors.As(err, &menuErr) {
		return menuErr.Msg, menuErr.Field, true
	}
	var termErr terms.ValidationError
	if errors.As(err, &termErr) {
		return termErr.Msg, termErr.Field, true
	}
	var authErr auth.ValidationError
	if errors.As(err, &authErr) {
		return authErr.Msg, authErr.Field, true
	}
	var mediaErr media.ValidationError
	if errors.As(err, &mediaErr) {
		return mediaErr.Msg, mediaErr.Field, true
	}
	var settingsErr settings.ValidationError
	if errors.As(err, &settingsErr) {
		return settingsErr.Msg, settingsErr.Field, true
	}
	var webhookErr webhooks.ValidationError
	if errors.As(err, &webhookErr) {
		return webhookErr.Msg, webhookErr.Field, true
	}
	return "", "", false
}

func codeForStatus(status int) string {
	switch status {
	case fiber.StatusBadRequest, fiber.StatusUnprocessableEntity:
		return "validation"
	case fiber.StatusUnauthorized:
		return "unauthorized"
	case fiber.StatusForbidden:
		return "forbidden"
	case fiber.StatusNotFound:
		return "not_found"
	case fiber.StatusConflict:
		return "conflict"
	case fiber.StatusRequestEntityTooLarge:
		return "too_large"
	case fiber.StatusTooManyRequests:
		return "rate_limited"
	}
	if status < 500 {
		return "bad_request"
	}
	return "internal"
}

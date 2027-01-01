package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"

	"gocms/api/internal/auth"
	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/media"
	"gocms/api/internal/netaccess"
	"gocms/api/internal/settings"
	"gocms/api/internal/webhooks"
)

type problemDetails struct {
	Proxy     string              `json:"proxy,omitempty"`
	Address   string              `json:"address,omitempty"`
	Type      string              `json:"type"`
	Title     string              `json:"title"`
	Status    int                 `json:"status"`
	Detail    string              `json:"detail"`
	Error     string              `json:"error"`
	Instance  string              `json:"instance"`
	Code      string              `json:"code"`
	RequestID string              `json:"request_id"`
	Errors    []problemFieldError `json:"errors,omitempty"`

	// CurrentVersion is set on a stale_version conflict.
	CurrentVersion *int `json:"current_version,omitempty"`
	// RequiredCapability names the capability a 403 from a route guard lacked.
	RequiredCapability string `json:"required_capability,omitempty"`
	// State says why an invite link is gone: expired, used or revoked.
	State string `json:"state,omitempty"`
	// Failure is the fixed monitoring-service failure code when a connection
	// check is refused; never the service's answer.
	Failure string `json:"failure,omitempty"`
	// Reason is the fixed refusal reason of a sign-in gateway pass check.
	Reason string `json:"reason,omitempty"`
}

type problemFieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	// Path and BlockType locate an invalid entry body block.
	Path      string `json:"path,omitempty"`
	BlockType string `json:"block_type,omitempty"`
}

type errorMapping struct {
	proxy    string
	address  string
	status   int
	detail   string
	code     string
	field    string
	path     string
	block    string
	logCause bool
	version  *int
	required string
	state    string
	failure  string
	reason   string
}

type unreadableRequestKey struct{}

// markUnreadableRequests marks requests the server can't parse for errorHandler:
// the parser's error quotes their headers.
func markUnreadableRequests(app *fiber.App) {
	server := app.Server()
	handle := server.ErrorHandler
	server.ErrorHandler = func(ctx *fasthttp.RequestCtx, err error) {
		ctx.SetUserValue(unreadableRequestKey{}, true)
		handle(ctx, err)
	}
}

// errorHandler maps known errors to status codes and hides everything else.
func errorHandler(c fiber.Ctx, err error) error {
	mapping := mapError(err)
	if mapping.status == fiber.StatusBadRequest && c.Locals(unreadableRequestKey{}) != nil {
		mapping.detail = "The request could not be read."
	}
	requestID := ensureRequestID(c)
	if mapping.logCause {
		// Log the cause server-side; never send it to the client.
		slog.ErrorContext(c.Context(), "request failed", "event", "request.failed", "method", c.Method(), "path", c.Path(), "request_id", requestID, "err", err)
	}
	problem := problemDetails{
		Proxy:     mapping.proxy,
		Address:   mapping.address,
		Type:      "about:blank",
		Title:     http.StatusText(mapping.status),
		Status:    mapping.status,
		Detail:    mapping.detail,
		Error:     mapping.detail,
		Instance:  c.Path(),
		Code:      mapping.code,
		RequestID: requestID,

		CurrentVersion:     mapping.version,
		RequiredCapability: mapping.required,
		State:              mapping.state,
		Failure:            mapping.failure,
		Reason:             mapping.reason,
	}
	if mapping.field != "" {
		problem.Errors = []problemFieldError{{Field: mapping.field, Message: mapping.detail, Path: mapping.path, BlockType: mapping.block}}
	}
	return c.Status(mapping.status).JSON(problem, "application/problem+json")
}

func mapError(err error) errorMapping {
	if missing, ok := errors.AsType[gatewayPassMissing](err); ok {
		return errorMapping{status: fiber.StatusUnprocessableEntity, code: "gateway_pass_missing", detail: "a valid pass for the new sign-in gateway settings is required", reason: missing.reason}
	}
	if errors.Is(err, errGatewayRequired) {
		return errorMapping{status: fiber.StatusForbidden, code: "gateway_required", detail: "a pass from the sign-in gateway is required"}
	}
	if errors.Is(err, errGatewayUnavailable) {
		return errorMapping{status: fiber.StatusServiceUnavailable, code: "gateway_unavailable", detail: "the sign-in gateway cannot be checked"}
	}
	if errors.Is(err, errNetworkAccessConfigured) {
		return errorMapping{status: fiber.StatusConflict, code: "network_access_configured", detail: "The allowed networks are set in the server's configuration; change ADMIN_NETWORK_ACCESS or ADMIN_NETWORK_ACCESS_FILE and restart the server."}
	}
	if errors.Is(err, netaccess.ErrWouldLockOut) {
		return errorMapping{status: fiber.StatusUnprocessableEntity, code: "would_lock_out", detail: "your address must belong to an all network"}
	}
	if proxy, ok := errors.AsType[networkProxyRefusal](err); ok {
		return errorMapping{status: fiber.StatusUnprocessableEntity, code: "proxy_not_trusted", detail: "proxy is not trusted", proxy: proxy.proxy}
	}
	if refusal, ok := errors.AsType[networkRefusal](err); ok {
		return errorMapping{status: fiber.StatusForbidden, detail: "network not allowed", code: "network_not_allowed", address: refusal.address}
	}
	mapping := errorMapping{
		status:   fiber.StatusInternalServerError,
		detail:   "internal error",
		code:     "internal",
		logCause: true,
	}
	if missing, ok := errors.AsType[auth.MissingCapabilityError](err); ok {
		return errorMapping{status: fiber.StatusForbidden, detail: "forbidden", code: "forbidden", required: string(missing.Capability)}
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		mapping.status, mapping.detail = fe.Code, fe.Message
		mapping.code = codeForStatus(fe.Code)
		mapping.logCause = false
		return mapping
	}
	if usage, ok := errors.AsType[content.AIUsageError](err); ok {
		return errorMapping{status: fiber.StatusBadRequest, detail: usage.Msg, code: "validation", field: "seo.ai_usage"}
	}
	if failure, ok := errors.AsType[monitoringTryFailure](err); ok {
		return errorMapping{status: fiber.StatusUnprocessableEntity, detail: err.Error(), code: "validation", failure: failure.MonitoringFailureCode()}
	}
	if detail, field, ok := validationError(err); ok {
		mapping := errorMapping{status: fiber.StatusUnprocessableEntity, detail: detail, code: "validation", field: field}
		if block, ok := errors.AsType[blockValidationFailure](err); ok {
			mapping.path, mapping.block = block.ValidationPath(), block.ValidationBlockType()
		}
		return mapping
	}
	if gone, ok := errors.AsType[auth.InviteGoneError](err); ok {
		return errorMapping{status: fiber.StatusGone, detail: gone.Error(), code: "gone", state: gone.State}
	}
	if errors.Is(err, errUserChanged) {
		return errorMapping{status: fiber.StatusConflict, code: "user_changed",
			detail: "This was typed as another user, so it was not saved. Sign in as that user to save it."}
	}
	if stale, ok := errors.AsType[content.StaleVersionError](err); ok {
		return errorMapping{status: fiber.StatusConflict, detail: stale.Error(), code: "stale_version", version: &stale.Current}
	}
	if _, ok := errors.AsType[*media.UnsettledReplaceError](err); ok {
		mapping.detail = "The file may or may not have been replaced: the server could not check. It checks again within about an hour, " +
			"and puts the old file back if the new one was not saved. You can also replace the file again now."
		return mapping
	}
	switch {
	case errors.Is(err, content.ErrForbidden), errors.Is(err, media.ErrForbidden):
		return errorMapping{status: fiber.StatusForbidden, detail: "forbidden", code: "forbidden"}
	case errors.Is(err, webhooks.ErrAddressHeld):
		return errorMapping{status: fiber.StatusForbidden, detail: err.Error(), code: "forbidden"}
	case errors.Is(err, content.ErrApprovalRequired):
		return errorMapping{status: fiber.StatusConflict, detail: err.Error(), code: "approval_required"}
	case errors.Is(err, settings.ErrBusy):
		return errorMapping{status: fiber.StatusConflict, code: "busy",
			detail: "The settings were not saved, because the server is still working on other changes. Please try again in a moment."}
	case errors.Is(err, errSecondStepRequired):
		return errorMapping{status: fiber.StatusForbidden, detail: err.Error(), code: "second_step_required"}
	case errors.Is(err, db.ErrNotFound):
		return errorMapping{status: fiber.StatusNotFound, detail: "not found", code: "not_found"}
	case errors.Is(err, db.ErrConflict):
		return errorMapping{status: fiber.StatusConflict, detail: err.Error(), code: "conflict"}
	case errors.Is(err, auth.ErrInvalidToken):
		return errorMapping{status: fiber.StatusUnauthorized, detail: "unauthorized", code: "unauthorized"}
	case db.IsUnstorableText(err):
		// Any text of the request can reach a query, so no route checks it first.
		return errorMapping{status: fiber.StatusUnprocessableEntity, detail: "text in the request is not valid UTF-8 or has a NUL character", code: "validation"}
	}
	return mapping
}

// validationFailure is a domain ValidationError: its message and field are
// safe to show to API callers.
type validationFailure interface {
	error
	ValidationField() string
}

// blockValidationFailure locates a validation failure inside an entry body.
type blockValidationFailure interface {
	error
	ValidationPath() string
	ValidationBlockType() string
}

func validationError(err error) (string, string, bool) {
	if v, ok := errors.AsType[validationFailure](err); ok {
		return v.Error(), v.ValidationField(), true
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
	case fiber.StatusPreconditionRequired:
		return "precondition_required"
	case fiber.StatusTooManyRequests:
		return "rate_limited"
	}
	if status < 500 {
		return "bad_request"
	}
	return "internal"
}

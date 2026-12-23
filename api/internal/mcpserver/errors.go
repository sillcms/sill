package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"

	"gocms/api/internal/content"
	"gocms/api/internal/menus"
	"gocms/api/internal/redirects"
	"gocms/api/internal/terms"
)

var errForbidden = errors.New("forbidden")

// errUnauthenticated is a write that reached a tool with no token user.
var errUnauthenticated = safeError("authentication required")

var errTooManyWrites = safeError("too many saves, try again in a minute")

type safeError string

func (e safeError) Error() string { return string(e) }

func parseUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return id, safeError("invalid id")
	}
	return id, nil
}

func parseRevisionUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return id, safeError("invalid revision id")
	}
	return id, nil
}

func safeToolError(ctx context.Context, tool string, err error) error {
	var safe safeError
	var contentValidation content.ValidationError
	var redirectValidation redirects.ValidationError
	var termValidation terms.ValidationError
	switch {
	case errors.As(err, &safe), errors.Is(err, errForbidden):
		return err
	case errors.As(err, &contentValidation):
		return errors.New(contentValidation.Msg)
	case errors.As(err, &redirectValidation):
		return errors.New(redirectValidation.Msg)
	case errors.As(err, &termValidation):
		return errors.New(termValidation.Msg)
	case errors.Is(err, content.ErrForbidden):
		return errForbidden
	case errors.Is(err, content.ErrSearchTimeout):
		return errors.New("search timed out")
	case errors.Is(err, content.ErrNotFound), errors.Is(err, redirects.ErrNotFound),
		errors.Is(err, menus.ErrNotFound), errors.Is(err, terms.ErrNotFound):
		return errors.New("not found")
	case errors.Is(err, content.ErrConflict), errors.Is(err, content.ErrAddressReserved), errors.Is(err, redirects.ErrConflict),
		errors.Is(err, content.ErrNoDraft), errors.As(err, new(content.StaleVersionError)):
		return errors.New(err.Error())
	}
	slog.ErrorContext(ctx, "MCP tool failed", "tool", tool, "err", err)
	return errors.New("internal error")
}

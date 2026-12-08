package idempotency

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
)

const Header = "Idempotency-Key"

// Middleware applies Idempotency-Key semantics to one admin create route.
// noReplay reports whether the route's successful response carries a one-time
// secret. Those responses are marked complete without storing their bodies.
// Other responses are stored only when the handler returns no error and a
// status below 500.
func Middleware(store *Store, noReplay func(method, path string) bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		key := c.Get(Header)
		if key == "" {
			return c.Next()
		}
		if len(key) > 255 || strings.TrimSpace(key) != key {
			return fiber.NewError(fiber.StatusBadRequest, "Idempotency-Key must be at most 255 characters without surrounding whitespace")
		}
		u, ok := auth.UserFromContext(c)
		if !ok {
			return fiber.NewError(fiber.StatusUnauthorized, "unauthorized")
		}
		bodyHash := requestBodyHash(c.Body(), c.Get(fiber.HeaderContentType))
		claim, err := store.Begin(c.Context(), u.ID, c.Method(), c.Path(), key, bodyHash[:])
		if errors.Is(err, ErrBodyMismatch) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "Idempotency-Key was already used with a different request body")
		}
		if errors.Is(err, ErrInProgress) {
			return fiber.NewError(fiber.StatusConflict, "a request with this Idempotency-Key is still in progress")
		}
		if errors.Is(err, ErrNotReplayable) {
			return fiber.NewError(fiber.StatusConflict, "the original response contains a one-time secret and cannot be replayed")
		}
		if err != nil {
			return err
		}
		if !claim.Owned {
			if claim.Stored.ContentType != "" {
				c.Set(fiber.HeaderContentType, claim.Stored.ContentType)
			}
			if claim.Stored.Location != "" {
				c.Set(fiber.HeaderLocation, claim.Stored.Location)
			}
			return c.Status(claim.Stored.Status).Send(claim.Stored.Body)
		}

		replayable := noReplay == nil || !noReplay(c.Method(), c.Route().Path)
		finished := false
		leaseLost := false
		noteLeaseLost := func() {
			if leaseLost {
				return
			}
			leaseLost = true
			slog.WarnContext(c.Context(), "idempotency lease lost", "event", "idempotency.lease_lost", "method", c.Method(), "path", c.Path())
		}
		release := func() error {
			held, err := store.Abandon(c.Context(), u.ID, c.Method(), c.Path(), key, claim.LeaseToken)
			if err != nil {
				return err
			}
			if !held {
				noteLeaseLost()
			}
			return nil
		}
		defer func() {
			if !finished {
				_ = release()
			}
		}()

		handlerErr := c.Next()
		if handlerErr != nil {
			return handlerErr
		}
		if c.Response().StatusCode() >= fiber.StatusInternalServerError {
			if err := release(); err != nil {
				return err
			}
			finished = true
			return nil
		}
		stored := StoredResponse{
			Status:      c.Response().StatusCode(),
			ContentType: string(c.Response().Header.ContentType()),
			Location:    string(c.Response().Header.Peek(fiber.HeaderLocation)),
			Body:        append([]byte(nil), c.Response().Body()...),
		}
		held, err := store.Complete(c.Context(), u.ID, c.Method(), c.Path(), key, claim.LeaseToken, stored, replayable)
		if err != nil {
			return err
		}
		if !held {
			noteLeaseLost()
		}
		finished = true
		return nil
	}
}

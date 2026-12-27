package idempotency

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
)

const Header = "Idempotency-Key"

type (
	claimKey struct{}
	// storedKey marks a request whose response CompleteTx has stored.
	storedKey struct{}
)

// requestClaim is the key a keyed request holds while its handler runs.
type requestClaim struct {
	userID     uuid.UUID
	key        string
	leaseToken uuid.UUID
	replayable bool
}

// CompleteTx stores the response already written to c in the handler's own
// transaction, so a crash right after the commit cannot run the request again
// once the lease expires. It does nothing for a request without a key, and
// returns ErrInProgress when another request took the key over, so the
// handler's transaction rolls back. The handler must return an error when its
// transaction does not commit: on success the middleware stores nothing more.
func CompleteTx(c fiber.Ctx, tx pgx.Tx) error {
	claim, ok := c.Locals(claimKey{}).(requestClaim)
	if !ok {
		return nil
	}
	held, err := complete(c.Context(), tx, claim.userID, c.Method(), c.Path(), claim.key, claim.leaseToken, responseOf(c), claim.replayable)
	if err != nil {
		return err
	}
	if !held {
		return ErrInProgress
	}
	c.Locals(storedKey{}, true)
	return nil
}

func responseOf(c fiber.Ctx) StoredResponse {
	return StoredResponse{
		Status:      c.Response().StatusCode(),
		ContentType: string(c.Response().Header.ContentType()),
		Location:    string(c.Response().Header.Peek(fiber.HeaderLocation)),
		Body:        append([]byte(nil), c.Response().Body()...),
	}
}

// credentialBodyHash folds the credential that authenticated the request into
// the body hash, so one session or token cannot receive a response stored for
// another credential of the same user.
func credentialBodyHash(c fiber.Ctx, u *auth.User, bodyHash [32]byte) ([32]byte, bool) {
	credential := ""
	switch {
	case u.APITokenID != nil:
		credential = "token:" + u.APITokenID.String()
	case u.OAuthFamilyID != nil:
		credential = "oauth:" + u.OAuthFamilyID.String()
	default:
		if sess, ok := auth.SessionFromContext(c); ok {
			credential = "session:" + sess.ID.String()
		}
	}
	if credential == "" {
		return [32]byte{}, false
	}
	material := append(bodyHash[:], 0)
	material = append(material, credential...)
	return sha256.Sum256(material), true
}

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
		bodyHash, ok := credentialBodyHash(c, u, requestBodyHash(c.Body(), c.Get(fiber.HeaderContentType)))
		if !ok {
			return fiber.NewError(fiber.StatusForbidden, "this credential cannot use Idempotency-Key")
		}
		claim, err := store.Begin(c.Context(), u.ID, c.Method(), c.Path(), key, bodyHash[:])
		if errors.Is(err, ErrBodyMismatch) {
			return fiber.NewError(fiber.StatusUnprocessableEntity, "Idempotency-Key was already used with a different request body or by another credential")
		}
		if errors.Is(err, ErrInProgress) {
			return inProgressError()
		}
		if errors.Is(err, ErrNotReplayable) {
			return fiber.NewError(fiber.StatusConflict, "the original response contains a one-time secret and cannot be replayed")
		}
		if err != nil {
			return err
		}
		if !claim.Owned {
			c.Locals(replayedKey{}, true)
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

		c.Locals(claimKey{}, requestClaim{userID: u.ID, key: key, leaseToken: claim.LeaseToken, replayable: replayable})
		handlerErr := c.Next()
		if errors.Is(handlerErr, ErrInProgress) {
			return inProgressError()
		}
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
		if c.Locals(storedKey{}) != nil {
			finished = true
			return nil
		}
		held, err := store.Complete(c.Context(), u.ID, c.Method(), c.Path(), key, claim.LeaseToken, responseOf(c), replayable)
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

type replayedKey struct{}

// Replayed reports whether the request was answered with a stored response, so
// that nothing was written.
func Replayed(c fiber.Ctx) bool {
	return c.Locals(replayedKey{}) != nil
}

func inProgressError() error {
	return fiber.NewError(fiber.StatusConflict, "a request with this Idempotency-Key is still in progress")
}

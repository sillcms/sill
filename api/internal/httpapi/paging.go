package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
)

const (
	defaultListLimit = 50
	maxListLimit     = 100
)

// listLimit reads a limit query value for admin list routes. Missing or
// non-positive limits fall back to the default; larger ones are clamped.
func listLimit(c fiber.Ctx) (int, error) {
	limit := defaultListLimit
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, fiber.NewError(fiber.StatusBadRequest, "limit must be an integer")
		}
		if n > 0 {
			limit = min(n, maxListLimit)
		}
	}
	return limit, nil
}

// listPage reads limit and offset query values for admin list routes.
func listPage(c fiber.Ctx) (int, int, error) {
	limit, err := listLimit(c)
	if err != nil {
		return 0, 0, err
	}
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return 0, 0, fiber.NewError(fiber.StatusBadRequest, "offset must be a non-negative integer")
		}
		offset = n
	}
	return limit, offset, nil
}

// listCursor reads the cursor query value of an admin list, nil when there is
// none.
func listCursor(c fiber.Ctx) (*db.Cursor, error) {
	raw := c.Query("cursor")
	if raw == "" {
		return nil, nil
	}
	cursor := new(db.Cursor)
	if err := cursor.UnmarshalText([]byte(raw)); err != nil {
		return nil, content.ValidationError{Msg: "cursor must be the next_cursor of an earlier page", Field: "cursor"}
	}
	return cursor, nil
}

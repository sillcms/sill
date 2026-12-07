package httpapi

import (
	"strconv"

	"github.com/gofiber/fiber/v3"
)

const (
	defaultListLimit = 50
	maxListLimit     = 100
)

// listPage reads limit and offset query values for admin list routes. Missing
// or non-positive limits fall back to the default; larger ones are clamped.
func listPage(c fiber.Ctx) (int, int, error) {
	limit, offset := defaultListLimit, 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, fiber.NewError(fiber.StatusBadRequest, "limit must be an integer")
		}
		if n > 0 {
			limit = min(n, maxListLimit)
		}
	}
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return 0, 0, fiber.NewError(fiber.StatusBadRequest, "offset must be a non-negative integer")
		}
		offset = n
	}
	return limit, offset, nil
}

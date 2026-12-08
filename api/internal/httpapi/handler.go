package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// bindBody decodes the JSON request body into a T.
func bindBody[T any](c fiber.Ctx) (T, error) {
	var in T
	if err := c.Bind().Body(&in); err != nil {
		return in, fiber.NewError(fiber.StatusBadRequest, "invalid JSON body")
	}
	return in, nil
}

type dataEnvelope struct {
	Data any `json:"data"`
}

// sendData answers with {"data": v}, the envelope every admin and legacy
// public response uses.
func sendData(c fiber.Ctx, status int, v any) error {
	return c.Status(status).JSON(dataEnvelope{Data: v})
}

// uuidParam reads the named route parameter as a UUID.
func uuidParam(c fiber.Ctx, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(name))
	if err != nil {
		return id, fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	return id, nil
}

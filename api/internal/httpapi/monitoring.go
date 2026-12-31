package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/logging"
)

type monitoringSource interface {
	Status() logging.MonitoringStatus
	TestLog(context.Context) (logging.MonitoringTestResult, error)
}

func registerMonitoringRoutes(adm fiber.Router, d Deps) {
	adm.Get("/monitoring", auth.Require(auth.CapIntegrationsManage), func(c fiber.Ctx) error {
		var status logging.MonitoringStatus
		if d.Monitoring != nil {
			status = d.Monitoring.Status()
		}
		return sendData(c, fiber.StatusOK, status)
	})

	limitTests := limitBy(auth.NewRateLimiter(10, 10*time.Minute), byUser, "too many test logs; try again in a few minutes")
	adm.Post("/monitoring/test", auth.Require(auth.CapIntegrationsManage), limitTests, func(c fiber.Ctx) error {
		if d.Monitoring == nil {
			return fiber.NewError(fiber.StatusConflict, "logs are not being sent")
		}
		result, err := d.Monitoring.TestLog(c.Context())
		switch {
		case errors.Is(err, logging.ErrMonitoringLogsOff):
			return fiber.NewError(fiber.StatusConflict, "logs are not being sent")
		case errors.Is(err, logging.ErrMonitoringTestRunning):
			return fiber.NewError(fiber.StatusConflict, "a test log is already being sent")
		case err != nil:
			return err
		}
		return sendData(c, fiber.StatusOK, result)
	})
}

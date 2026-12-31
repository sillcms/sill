package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/logging"
	"gocms/api/internal/monitoring"
)

type monitoringSource interface {
	Status() logging.MonitoringStatus
	TestLog(context.Context) (logging.MonitoringTestResult, error)
}

type monitoringConnectionStore interface {
	Connection(context.Context) (monitoring.Connection, error)
}

type monitoringStatusAnswer struct {
	Logs       logging.SignalStatus   `json:"logs"`
	Metrics    logging.SignalStatus   `json:"metrics"`
	Source     string                 `json:"source"`
	Connection *monitoring.Connection `json:"connection"`
}

func registerMonitoringRoutes(adm fiber.Router, d Deps) {
	adm.Get("/monitoring", auth.Require(auth.CapIntegrationsManage), func(c fiber.Ctx) error {
		var runtime logging.MonitoringStatus
		if d.Monitoring != nil {
			runtime = d.Monitoring.Status()
		}
		answer := monitoringStatusAnswer{Logs: runtime.Logs, Metrics: runtime.Metrics}
		if d.MonitoringConnections != nil {
			connection, err := d.MonitoringConnections.Connection(c.Context())
			if err != nil && !errors.Is(err, monitoring.ErrNoConnection) {
				return err
			}
			if err == nil {
				answer.Connection = &connection
			}
		}
		switch {
		case d.MonitoringEnvironment:
			answer.Source = "environment"
		case answer.Connection != nil:
			answer.Source = "admin"
		}
		return sendData(c, fiber.StatusOK, answer)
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

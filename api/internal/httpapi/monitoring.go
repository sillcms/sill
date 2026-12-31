package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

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
	Credentials(context.Context) (monitoring.Credentials, error)
	Connect(context.Context, monitoring.Input, uuid.UUID) (monitoring.Connection, error)
	Replace(context.Context, uuid.UUID, uuid.UUID, monitoring.Input) (monitoring.Connection, error)
	ValidateDetails(monitoring.Input) (monitoring.Input, error)
}

type monitoringConnectionTester interface {
	TestConnection(context.Context, *logging.ExporterConfig) (logging.MonitoringTestResult, error)
}

type monitoringTryFailure string

func (f monitoringTryFailure) Error() string {
	return "the monitoring service did not accept the connection"
}

func (f monitoringTryFailure) MonitoringFailureCode() string { return string(f) }

type monitoringConnectionInput struct {
	Label      string         `json:"label"`
	Address    string         `json:"address"`
	HeaderName string         `json:"header_name"`
	Key        logging.Secret `json:"key"`
	Logs       bool           `json:"logs"`
	Metrics    bool           `json:"metrics"`
	Version    *uuid.UUID     `json:"version"`
}

func monitoringTransport(d Deps) http.RoundTripper {
	if d.MonitoringTransport != nil {
		return d.MonitoringTransport
	}
	return monitoring.ExportTransport(false)
}

func monitoringCandidate(in monitoring.Input, transport http.RoundTripper) *logging.ExporterConfig {
	return &logging.ExporterConfig{
		Address: in.Address, HeaderName: in.HeaderName, Key: in.Key,
		Logs: in.Logs, Metrics: in.Metrics, Transport: transport,
	}
}

func tryMonitoringConnection(c fiber.Ctx, d Deps, tries *auth.RateLimiter, in monitoring.Input) error {
	if d.MonitoringConnectionTester == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "monitoring connection checks are not configured")
	}
	decision := tries.Decide(byUser(c))
	setRateLimitHeaders(c, tries.Max, decision)
	if !decision.Allowed {
		return refuseRateLimited(c, decision.RetryAfter, "too many monitoring connection tries")
	}
	result, err := d.MonitoringConnectionTester.TestConnection(c.Context(), monitoringCandidate(in, monitoringTransport(d)))
	if err != nil {
		return err
	}
	if !result.Accepted {
		return monitoringTryFailure(result.Failure)
	}
	return nil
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

	tries := auth.NewRateLimiter(10, 10*time.Minute)
	adm.Put("/monitoring/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		if d.MonitoringEnvironment {
			return fiber.NewError(fiber.StatusConflict, "The server's environment sets the monitoring service.")
		}
		if d.MonitoringConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "monitoring connections are not configured")
		}
		body, err := bindBody[monitoringConnectionInput](c)
		if err != nil {
			return err
		}
		in, err := d.MonitoringConnections.ValidateDetails(monitoring.Input{
			Label: body.Label, Address: body.Address, HeaderName: body.HeaderName,
			Logs: body.Logs, Metrics: body.Metrics,
		})
		if err != nil {
			return err
		}
		in.Key = body.Key
		existing, err := d.MonitoringConnections.Connection(c.Context())
		if err != nil && !errors.Is(err, monitoring.ErrNoConnection) {
			return err
		}
		exists := err == nil
		if exists && (body.Version == nil || *body.Version != existing.Version) {
			return monitoring.ErrConnectionChanged
		}
		if in.Key == "" {
			if exists && in.Address == existing.Address && in.HeaderName == existing.HeaderName {
				credentials, err := d.MonitoringConnections.Credentials(c.Context())
				switch {
				case errors.Is(err, monitoring.ErrNoConnection):
					return monitoring.ErrConnectionChanged
				case errors.Is(err, monitoring.ErrKeyUnreadable):
					return monitoring.ValidationError{Msg: "key is required because the saved key cannot be read", Field: "key"}
				case err != nil:
					return err
				}
				in.Key = credentials.Key
			}
		}
		if err := monitoring.ValidateKey(in.Key); err != nil {
			return err
		}
		if err := tryMonitoringConnection(c, d, tries, in); err != nil {
			return err
		}
		u, _ := auth.UserFromContext(c)
		var connection monitoring.Connection
		if exists {
			connection, err = d.MonitoringConnections.Replace(c.Context(), existing.ID, existing.Version, in)
		} else {
			connection, err = d.MonitoringConnections.Connect(c.Context(), in, u.ID)
		}
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, connection)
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

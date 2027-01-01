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
	TestLogIf(context.Context, func() bool) (logging.MonitoringTestResult, error)
}

type monitoringConnectionStore interface {
	Connection(context.Context) (monitoring.Connection, error)
	Credentials(context.Context) (monitoring.Credentials, error)
	Connect(context.Context, monitoring.Input, uuid.UUID) (monitoring.Connection, error)
	Replace(context.Context, uuid.UUID, uuid.UUID, monitoring.Input) (monitoring.Connection, error)
	Update(context.Context, uuid.UUID, uuid.UUID, monitoring.Settings) (monitoring.Connection, error)
	Delete(context.Context, uuid.UUID, uuid.UUID) (monitoring.Connection, error)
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

type monitoringSettingsInput struct {
	Label   *string `json:"label"`
	Logs    *bool   `json:"logs"`
	Metrics *bool   `json:"metrics"`
	Enabled *bool   `json:"enabled"`
}

func ifMatchMonitoringVersion(c fiber.Ctx) (uuid.UUID, error) {
	ifMatch := c.Get(fiber.HeaderIfMatch)
	example := `"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"`
	if ifMatch == "" {
		return uuid.Nil, fiber.NewError(fiber.StatusPreconditionRequired, `If-Match header with the monitoring connection version is required, e.g. If-Match: `+example)
	}
	if len(ifMatch) < 3 || ifMatch[0] != '"' || ifMatch[len(ifMatch)-1] != '"' {
		return uuid.Nil, fiber.NewError(fiber.StatusBadRequest, `If-Match must be one quoted monitoring connection version, e.g. If-Match: `+example)
	}
	version, err := uuid.Parse(ifMatch[1 : len(ifMatch)-1])
	if err != nil {
		return uuid.Nil, fiber.NewError(fiber.StatusBadRequest, `If-Match must be one quoted monitoring connection version, e.g. If-Match: `+example)
	}
	return version, nil
}

func shownMonitoringConnection(c fiber.Ctx, store monitoringConnectionStore) (monitoring.Connection, error) {
	version, err := ifMatchMonitoringVersion(c)
	if err != nil {
		return monitoring.Connection{}, err
	}
	connection, err := store.Connection(c.Context())
	if errors.Is(err, monitoring.ErrNoConnection) || err == nil && connection.Version != version {
		return monitoring.Connection{}, monitoring.ErrConnectionChanged
	}
	if err != nil {
		return monitoring.Connection{}, err
	}
	return connection, nil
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
	UpToDate   bool                   `json:"up_to_date"`
}

func registerMonitoringRoutes(adm fiber.Router, d Deps) {
	adm.Get("/monitoring", auth.Require(auth.CapIntegrationsManage), func(c fiber.Ctx) error {
		var answer monitoringStatusAnswer
		version := uuid.Nil
		if d.MonitoringConnections != nil {
			connection, err := d.MonitoringConnections.Connection(c.Context())
			if err != nil && !errors.Is(err, monitoring.ErrNoConnection) {
				return err
			}
			if err == nil {
				answer.Connection = &connection
				version = connection.Version
			}
		}
		// Asked on both sides of the read: a switch in between would pair this
		// version with another one's status.
		follows := func() bool { return d.MonitoringFollows == nil || d.MonitoringFollows(version) }
		before := follows()
		if d.Monitoring != nil {
			runtime := d.Monitoring.Status()
			answer.Logs, answer.Metrics = runtime.Logs, runtime.Metrics
		}
		answer.UpToDate = before && follows()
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
		if exists != (body.Version != nil) || exists && *body.Version != existing.Version {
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
				if credentials.Connection.Version != existing.Version {
					return monitoring.ErrConnectionChanged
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
		note := auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label}
		if exists {
			note.Action = "monitoring.connection_change"
		}
		noteAudit(c, note)
		return sendData(c, fiber.StatusOK, connection)
	})

	adm.Patch("/monitoring/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		if d.MonitoringConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "monitoring connections are not configured")
		}
		current, err := shownMonitoringConnection(c, d.MonitoringConnections)
		if err != nil {
			return err
		}
		body, err := bindBody[monitoringSettingsInput](c)
		if err != nil {
			return err
		}
		label, logs, metrics, enabled := current.Label, current.Logs, current.Metrics, current.Enabled
		if body.Label != nil {
			label = *body.Label
		}
		if body.Logs != nil {
			logs = *body.Logs
		}
		if body.Metrics != nil {
			metrics = *body.Metrics
		}
		if body.Enabled != nil {
			enabled = *body.Enabled
		}
		turnsOn := enabled && (!current.Enabled || logs && !current.Logs || metrics && !current.Metrics)
		if turnsOn {
			candidate, err := d.MonitoringConnections.ValidateDetails(monitoring.Input{
				Label: label, Address: current.Address, HeaderName: current.HeaderName,
				Logs: logs, Metrics: metrics,
			})
			if err != nil {
				return err
			}
			credentials, err := d.MonitoringConnections.Credentials(c.Context())
			switch {
			case errors.Is(err, monitoring.ErrNoConnection):
				return monitoring.ErrConnectionChanged
			case errors.Is(err, monitoring.ErrKeyUnreadable):
				return monitoring.ValidationError{Msg: "the saved key cannot be read; replace the connection", Field: "enabled"}
			case err != nil:
				return err
			}
			if credentials.Connection.Version != current.Version {
				return monitoring.ErrConnectionChanged
			}
			if err := tryMonitoringConnection(c, d, tries, monitoring.Input{
				Label: candidate.Label, Address: current.Address, HeaderName: current.HeaderName, Key: credentials.Key,
				Logs: logs, Metrics: metrics,
			}); err != nil {
				return err
			}
		}
		connection, err := d.MonitoringConnections.Update(c.Context(), current.ID, current.Version, monitoring.Settings{
			Label: body.Label, Logs: body.Logs, Metrics: body.Metrics, Enabled: body.Enabled,
		})
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, connection)
	})

	adm.Delete("/monitoring/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		if d.MonitoringConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "monitoring connections are not configured")
		}
		connection, err := shownMonitoringConnection(c, d.MonitoringConnections)
		if err != nil {
			return err
		}
		if _, err := d.MonitoringConnections.Delete(c.Context(), connection.ID, connection.Version); err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return c.SendStatus(fiber.StatusNoContent)
	})

	limitTests := limitBy(auth.NewRateLimiter(10, 10*time.Minute), byUser, "too many test logs; try again in a few minutes")
	adm.Post("/monitoring/test", auth.Require(auth.CapIntegrationsManage), limitTests, func(c fiber.Ctx) error {
		if d.Monitoring == nil {
			return fiber.NewError(fiber.StatusConflict, "logs are not being sent")
		}
		// What the environment sets has no version.
		runsShown := func() bool { return true }
		if d.MonitoringFollows != nil || c.Get(fiber.HeaderIfMatch) != "" {
			shown, err := ifMatchMonitoringVersion(c)
			if err != nil {
				return err
			}
			runsShown = func() bool { return d.MonitoringFollows != nil && d.MonitoringFollows(shown) }
		}
		otherVersion := fiber.NewError(fiber.StatusConflict, "This server doesn't run the connection the page shows. Reload the page, or try again in a minute.")
		result, err := d.Monitoring.TestLogIf(c.Context(), runsShown)
		switch {
		case errors.Is(err, logging.ErrMonitoringSwitched), !runsShown():
			return otherVersion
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

package httpapi

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
)

type publishingHostStatus struct {
	Connected   bool                    `json:"connected"`
	Environment *deploy.HostEnvironment `json:"environment"`
	Connection  *deploy.HostConnection  `json:"connection"`
}

type publishingHostKeyInput struct {
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	AccountID string `json:"account_id"`
	Project   string `json:"project"`
}

type publishingHostTestResult struct {
	OK       bool                 `json:"ok"`
	Projects []deploy.HostProject `json:"projects"`
}

func registerPublishingHostRoutes(adm fiber.Router, d Deps) {
	adm.Get("/integrations/publishing", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		status := publishingHostStatus{Environment: d.PublishingHostEnv}
		if d.HostConnections != nil {
			connection, err := d.HostConnections.Connection(c.Context())
			if err != nil && !errors.Is(err, deploy.ErrNoHostConnection) {
				return err
			}
			if err == nil {
				status.Connected = true
				status.Connection = &connection
			}
		}
		return sendData(c, fiber.StatusOK, status)
	})

	adm.Post("/integrations/publishing/test", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		in, err := bindBody[publishingHostKeyInput](c)
		if err != nil {
			return err
		}
		host, creds, err := publishingHostCredentials(d, in)
		if err != nil {
			return err
		}
		projects, err := host.Projects(c.Context(), creds)
		if err != nil {
			return publishingHostError(err)
		}
		return sendData(c, fiber.StatusOK, publishingHostTestResult{OK: true, Projects: projects})
	})

	adm.Put("/integrations/publishing/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		if d.HostConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "host connections are not configured")
		}
		in, err := bindBody[publishingHostKeyInput](c)
		if err != nil {
			return err
		}
		host, creds, err := publishingHostCredentials(d, in)
		if err != nil {
			return err
		}
		project, err := host.EnsureProject(c.Context(), creds, in.Project)
		if err != nil {
			return publishingHostError(err)
		}
		u, _ := auth.UserFromContext(c)
		connection, err := d.HostConnections.Connect(c.Context(), deploy.HostConnectionInput{
			Kind: in.Kind, AccountID: in.AccountID, Project: project.Name, ProjectID: project.ID,
			Address: project.Address, CreatedBy: u.ID,
		}, in.Key)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, connection)
	})
}

func publishingHostCredentials(d Deps, in publishingHostKeyInput) (deploy.Host, deploy.HostCredentials, error) {
	host, ok := d.PublishingHosts[in.Kind]
	if !ok {
		return nil, deploy.HostCredentials{}, deploy.ValidationError{Msg: "kind must be cloudflare", Field: "kind"}
	}
	if in.Key == "" {
		return nil, deploy.HostCredentials{}, deploy.ValidationError{Msg: "key is required", Field: "key"}
	}
	return host, deploy.HostCredentials{Token: in.Key, AccountID: in.AccountID, Project: in.Project, Branch: "main"}, nil
}

// publishingHostError turns the fixed host failures into field validation
// without copying a host response body into the answer.
func publishingHostError(err error) error {
	switch {
	case errors.Is(err, deploy.ErrHostKeyRefused):
		return deploy.ValidationError{Msg: "the host refused the API key", Field: "key"}
	case errors.Is(err, deploy.ErrHostProjectMissing):
		return deploy.ValidationError{Msg: "the host project does not exist", Field: "project"}
	default:
		return err
	}
}

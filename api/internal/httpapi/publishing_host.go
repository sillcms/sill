package httpapi

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"gocms/api/internal/auth"
	"gocms/api/internal/deploy"
	sitesettings "gocms/api/internal/settings"
)

type hostConnectionStore interface {
	Connection(context.Context) (deploy.HostConnection, error)
	Connect(context.Context, deploy.HostConnectionInput, string) (deploy.HostConnection, error)
	CredentialsForCheck(context.Context) (deploy.HostCredentials, error)
	ReplaceToken(context.Context, uuid.UUID, uuid.UUID, bool, string) error
	UpdateSettings(context.Context, uuid.UUID, uuid.UUID, bool, bool, bool) (deploy.HostConnection, error)
	Disconnect(context.Context, uuid.UUID, uuid.UUID, bool) error
}

type publishingHostStatus struct {
	Connected               bool                    `json:"connected"`
	Environment             *deploy.HostEnvironment `json:"environment"`
	Connection              *deploy.HostConnection  `json:"connection"`
	UploadAvailable         bool                    `json:"upload_available"`
	UploadUnavailableReason string                  `json:"upload_unavailable_reason"`
}

func publishingUploadAvailability(c fiber.Ctx, d Deps) (bool, string, error) {
	if !d.PublishingUploadsConfigured {
		return false, "publisher_off", nil
	}
	if d.Settings == nil {
		return true, "", nil
	}
	mode, err := d.Settings.RenderMode(c.Context())
	if err != nil {
		return false, "", err
	}
	if mode != sitesettings.RenderStatic {
		return false, "render_mode", nil
	}
	return true, "", nil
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

// ifMatchHostConnectionVersion reads the connection version a write was made
// against. It is one strong quoted entity tag holding the opaque version the
// status or a write answer returned.
func ifMatchHostConnectionVersion(c fiber.Ctx) (uuid.UUID, error) {
	ifMatch := c.Get(fiber.HeaderIfMatch)
	example := `"7f1f6f18-7d6a-4f7d-a8fb-c89f1d9a0001"`
	if ifMatch == "" {
		return uuid.Nil, fiber.NewError(fiber.StatusPreconditionRequired, `If-Match header with the publishing host connection version is required, e.g. If-Match: `+example)
	}
	if len(ifMatch) < 3 || ifMatch[0] != '"' || ifMatch[len(ifMatch)-1] != '"' {
		return uuid.Nil, fiber.NewError(fiber.StatusBadRequest, `If-Match must be one quoted publishing host connection version, e.g. If-Match: `+example)
	}
	version, err := uuid.Parse(ifMatch[1 : len(ifMatch)-1])
	if err != nil {
		return uuid.Nil, fiber.NewError(fiber.StatusBadRequest, `If-Match must be one quoted publishing host connection version, e.g. If-Match: `+example)
	}
	return version, nil
}

// shownHostConnection returns the stored connection the request's If-Match
// names. A write made against any other one, or one that is gone, is refused
// here, before it is judged by that connection's state or sends a key to its
// account.
func shownHostConnection(c fiber.Ctx, d Deps) (deploy.HostConnection, error) {
	version, err := ifMatchHostConnectionVersion(c)
	if err != nil {
		return deploy.HostConnection{}, err
	}
	connection, err := d.HostConnections.Connection(c.Context())
	if errors.Is(err, deploy.ErrNoHostConnection) || err == nil && connection.Version != version {
		return deploy.HostConnection{}, deploy.ErrHostConnectionChanged
	}
	if err != nil {
		return deploy.HostConnection{}, err
	}
	return connection, nil
}

func registerPublishingHostRoutes(adm fiber.Router, d Deps) {
	keyChecks := auth.NewRateLimiter(10, time.Minute)
	limited := limitBy(keyChecks, byUser, "too many publishing host key checks")
	adm.Get("/integrations/publishing", auth.Require(auth.CapIntegrationsRead), func(c fiber.Ctx) error {
		uploadAvailable, uploadUnavailableReason, err := publishingUploadAvailability(c, d)
		if err != nil {
			return err
		}
		status := publishingHostStatus{Environment: d.PublishingHostEnv, UploadAvailable: uploadAvailable, UploadUnavailableReason: uploadUnavailableReason}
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

	adm.Post("/integrations/publishing/test", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), limited, func(c fiber.Ctx) error {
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
			countRefusedPublishingKey(c, keyChecks, err)
			return publishingHostError(err)
		}
		if in.Project != "" {
			if _, err := host.Project(c.Context(), creds); err != nil {
				countRefusedPublishingKey(c, keyChecks, err)
				return publishingHostError(err)
			}
			if err := host.TestPublish(c.Context(), creds); err != nil {
				countRefusedPublishingKey(c, keyChecks, err)
				return publishingHostPublishError(err)
			}
		}
		return sendData(c, fiber.StatusOK, publishingHostTestResult{OK: true, Projects: projects})
	})

	adm.Put("/integrations/publishing/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), limited, func(c fiber.Ctx) error {
		if !d.PublishingUploadsConfigured {
			return fiber.NewError(fiber.StatusConflict, "this server is not set up to upload to a publishing host")
		}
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
		if in.Project == "" {
			return deploy.ValidationError{Msg: "project is required", Field: "project"}
		}
		project, err := host.Project(c.Context(), creds)
		if err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return publishingHostError(err)
		}
		if err := host.TestPublish(c.Context(), creds); err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return publishingHostPublishError(err)
		}
		u, _ := auth.UserFromContext(c)
		connection, err := d.HostConnections.Connect(c.Context(), deploy.HostConnectionInput{
			Kind: in.Kind, AccountID: in.AccountID, Project: project.Name, ProductionBranch: project.ProductionBranch,
			ProjectID: project.ID, Address: project.Address, CreatedBy: u.ID,
		}, in.Key)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, connection)
	})

	adm.Post("/integrations/publishing/connection/test", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), limited, func(c fiber.Ctx) error {
		if d.HostConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "host connections are not configured")
		}
		connection, err := d.HostConnections.Connection(c.Context())
		if err != nil {
			return err
		}
		host, ok := d.PublishingHosts[connection.Kind]
		if !ok {
			return fiber.NewError(fiber.StatusInternalServerError, "unknown publishing host")
		}
		creds, err := d.HostConnections.CredentialsForCheck(c.Context())
		if err != nil {
			return publishingHostError(err)
		}
		if _, err := host.Test(c.Context(), creds); err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return storedPublishingHostError(err)
		}
		if err := host.TestPublish(c.Context(), creds); err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return publishingHostPublishError(err)
		}
		noteAudit(c, auditNote{ObjectID: creds.ConnectionID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, publishingHostTestResult{OK: true})
	})

	adm.Put("/integrations/publishing/connection/settings", auth.Require(auth.CapIntegrationsManage), func(c fiber.Ctx) error {
		if d.HostConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "host connections are not configured")
		}
		current, err := shownHostConnection(c, d)
		if err != nil {
			return err
		}
		in, err := bindBody[struct {
			AutoPublish *bool `json:"auto_publish"`
			Enabled     *bool `json:"enabled"`
		}](c)
		if err != nil {
			return err
		}
		if in.AutoPublish == nil {
			return deploy.ValidationError{Msg: "auto_publish is required", Field: "auto_publish"}
		}
		if in.Enabled == nil {
			return deploy.ValidationError{Msg: "enabled is required", Field: "enabled"}
		}
		if *in.Enabled && *in.AutoPublish && !current.FirstPublishDone {
			return deploy.ValidationError{Msg: "automatic publishing needs a successful manual publish first", Field: "auto_publish"}
		}
		if *in.Enabled && (!current.Enabled || *in.AutoPublish && !current.AutoPublish) {
			if u, _ := auth.UserFromContext(c); u.Scopes != nil {
				return fiber.NewError(fiber.StatusForbidden, "scoped tokens cannot turn on a publishing host or its automatic publishing")
			}
			if err := secondStepMissing(c, d); err != nil {
				return err
			}
		}
		if *in.Enabled && !current.Enabled {
			host, ok := d.PublishingHosts[current.Kind]
			if !ok {
				return fiber.NewError(fiber.StatusInternalServerError, "unknown publishing host")
			}
			creds, err := d.HostConnections.CredentialsForCheck(c.Context())
			if errors.Is(err, deploy.ErrNoHostConnection) {
				return deploy.ErrHostConnectionChanged
			}
			if err != nil {
				return publishingHostError(err)
			}
			decision := keyChecks.Decide(byUser(c))
			setRateLimitHeaders(c, keyChecks.Max, decision)
			if !decision.Allowed {
				return refuseRateLimited(c, decision.RetryAfter, "too many publishing host key checks")
			}
			if _, err := host.Test(c.Context(), creds); err != nil {
				countRefusedPublishingKey(c, keyChecks, err)
				return storedPublishingHostError(err)
			}
			if err := host.TestPublish(c.Context(), creds); err != nil {
				countRefusedPublishingKey(c, keyChecks, err)
				return publishingHostPublishError(err)
			}
		}
		connection, err := d.HostConnections.UpdateSettings(c.Context(), current.ID, current.Version, current.Restored, *in.AutoPublish, *in.Enabled)
		if err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return sendData(c, fiber.StatusOK, connection)
	})

	adm.Delete("/integrations/publishing/connection", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), func(c fiber.Ctx) error {
		if d.HostConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "host connections are not configured")
		}
		connection, err := shownHostConnection(c, d)
		if err != nil {
			return err
		}
		if err := d.HostConnections.Disconnect(c.Context(), connection.ID, connection.Version, connection.Restored); err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return c.SendStatus(fiber.StatusNoContent)
	})

	adm.Post("/integrations/publishing/connection/replace-key", auth.Require(auth.CapIntegrationsManage), refuseScopedToken, requireSecondStep(d), limited, func(c fiber.Ctx) error {
		if d.HostConnections == nil {
			return fiber.NewError(fiber.StatusServiceUnavailable, "host connections are not configured")
		}
		connection, err := shownHostConnection(c, d)
		if err != nil {
			return err
		}
		in, err := bindBody[struct {
			Key string `json:"key"`
		}](c)
		if err != nil {
			return err
		}
		if in.Key == "" {
			return deploy.ValidationError{Msg: "key is required", Field: "key"}
		}
		host, ok := d.PublishingHosts[connection.Kind]
		if !ok {
			return fiber.NewError(fiber.StatusInternalServerError, "unknown publishing host")
		}
		creds := deploy.HostCredentials{Token: in.Key, AccountID: connection.AccountID, Project: connection.Project, ProjectID: connection.ProjectID, Branch: "main"}
		if _, err := host.Test(c.Context(), creds); err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return storedPublishingHostError(err)
		}
		if err := host.TestPublish(c.Context(), creds); err != nil {
			countRefusedPublishingKey(c, keyChecks, err)
			return publishingHostPublishError(err)
		}
		if err := d.HostConnections.ReplaceToken(c.Context(), connection.ID, connection.Version, connection.Restored, in.Key); err != nil {
			return err
		}
		noteAudit(c, auditNote{ObjectID: connection.ID.String(), ObjectName: connection.Label})
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func publishingHostCredentials(d Deps, in publishingHostKeyInput) (deploy.Host, deploy.HostCredentials, error) {
	host, ok := d.PublishingHosts[in.Kind]
	if !ok {
		return nil, deploy.HostCredentials{}, deploy.ValidationError{Msg: "kind must be cloudflare or netlify", Field: "kind"}
	}
	if in.Key == "" {
		return nil, deploy.HostCredentials{}, deploy.ValidationError{Msg: "key is required", Field: "key"}
	}
	if err := deploy.ValidateHostProject(in.Kind, in.AccountID, in.Project, true); err != nil {
		return nil, deploy.HostCredentials{}, err
	}
	return host, deploy.HostCredentials{Token: in.Key, AccountID: in.AccountID, Project: in.Project, Branch: "main"}, nil
}

// countRefusedPublishingKey counts a refused key a second time against the
// shared limit, so probing keys spends the allowance twice as fast.
func countRefusedPublishingKey(c fiber.Ctx, limiter *auth.RateLimiter, err error) {
	if errors.Is(err, deploy.ErrHostKeyRefused) {
		limiter.Decide(byUser(c))
	}
}

// publishingHostPublishError uses the permission failure's more specific fixed
// text only for the upload-token check; an ordinary key refusal keeps the
// general text.
func publishingHostPublishError(err error) error {
	if reason := deploy.NetlifyFailureReason(err); reason != "" {
		return publishingHostError(err)
	}
	if errors.Is(err, deploy.ErrHostKeyRefused) {
		return deploy.ValidationError{Msg: "the key can read the project but can't publish to it; it needs the permission Account, Cloudflare Pages, Edit", Field: "key"}
	}
	return publishingHostError(err)
}

// storedPublishingHostError is publishingHostError for a check of the stored
// connection, where a missing or replaced project needs a new connection: a
// project created again under the same name has another id.
func storedPublishingHostError(err error) error {
	switch {
	case errors.Is(err, deploy.ErrHostProjectMissing):
		return deploy.ValidationError{Msg: "the project no longer exists; create it at the host, then disconnect and connect again", Field: "project"}
	case errors.Is(err, deploy.ErrHostProjectReplaced):
		return deploy.ValidationError{Msg: "the project at the host is not the one that was connected; disconnect, then connect again", Field: "project"}
	default:
		return publishingHostError(err)
	}
}

// publishingHostError turns the fixed host failures into field validation
// without copying a host response body into the answer.
func publishingHostError(err error) error {
	if reason := deploy.NetlifyFailureReason(err); reason != "" {
		switch reason {
		case deploy.ReasonNetlifyKeyRefused:
			return deploy.ValidationError{Msg: reason, Field: "key"}
		case deploy.ReasonNetlifyRateLimited:
			return deploy.ValidationError{Msg: "Netlify allows no more requests right now. Try again in a few minutes."}
		case deploy.ReasonNetlifyFailed, deploy.ReasonNetlifyTimedOut:
			return deploy.ValidationError{Msg: "Netlify can't be reached right now or gave an answer that Sill can't use. Try again in a few minutes."}
		default:
			return deploy.ValidationError{Msg: reason, Field: "project"}
		}
	}
	switch {
	case errors.Is(err, deploy.ErrHostKeyUnreadable):
		return deploy.ValidationError{Msg: "the saved key can't be read any more; replace it", Field: "key"}
	case errors.Is(err, deploy.ErrHostKeyRefused):
		return deploy.ValidationError{Msg: "the host refused the API key", Field: "key"}
	case errors.Is(err, deploy.ErrHostProjectMissing):
		return deploy.ValidationError{Msg: "the host project does not exist", Field: "project"}
	default:
		return err
	}
}

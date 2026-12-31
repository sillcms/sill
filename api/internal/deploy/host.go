package deploy

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// HostCredentials are the unsealed secrets and identifiers a publishing host
// needs. They never cross an API boundary.
type HostCredentials struct {
	Kind      string
	Token     string
	AccountID string
	Project   string
	ProjectID string
	Branch    string
	// ConnectionID and ConnectionRestored identify the stored connection a
	// publish read, so its completion record cannot land on a replacement.
	ConnectionID       uuid.UUID
	ConnectionRestored bool
}

// HostTestResult reports what a credential check reached.
type HostTestResult struct {
	ProjectReachable bool
}

// HostProject is one project a publishing host can receive the static site.
type HostProject struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Address          string `json:"address"`
	ProductionBranch string `json:"production_branch"`
}

// Host is a publishing target for a built static site.
type Host interface {
	Kind() string
	Test(ctx context.Context, creds HostCredentials) (HostTestResult, error)
	TestPublish(ctx context.Context, creds HostCredentials) error
	Projects(ctx context.Context, creds HostCredentials) ([]HostProject, error)
	Project(ctx context.Context, creds HostCredentials) (HostProject, error)
}

// ErrHostKeyRefused means the host would not accept the credential. Its text
// is safe to show; host error bodies are never copied into it.
var ErrHostKeyRefused = errors.New("the host refused the API key")

// ErrHostProjectMissing means the host account has no project of that name.
var ErrHostProjectMissing = errors.New("the host project does not exist")

// ErrHostProjectReplaced means the project of that name is not the connected one.
var ErrHostProjectReplaced = errors.New("the host project was replaced and has to be connected again")

// HostEnvironment is the operator-configured publishing connection that wins
// over a stored one. It carries no token.
type HostEnvironment struct {
	Kind    string `json:"kind"`
	Project string `json:"project"`
	Address string `json:"address"`
}

// DefaultPublishingHosts are the host implementations the server can connect.
func DefaultPublishingHosts() map[string]Host {
	return map[string]Host{"cloudflare": NewCloudflareHost(nil), "netlify": NewNetlifyHost(nil)}
}

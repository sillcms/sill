package deploy

import (
	"context"
	"errors"
)

// HostCredentials are the unsealed secrets and identifiers a publishing host
// needs. They never cross an API boundary.
type HostCredentials struct {
	Token     string
	AccountID string
	Project   string
	Branch    string
}

// HostTestResult reports what a credential check reached.
type HostTestResult struct {
	ProjectReachable bool
}

// HostProject is one project a publishing host can receive the static site.
type HostProject struct {
	ID               string
	Name             string
	Address          string
	ProductionBranch string
}

// Host is a publishing target for a built static site.
type Host interface {
	Kind() string
	Test(ctx context.Context, creds HostCredentials) (HostTestResult, error)
	Projects(ctx context.Context, creds HostCredentials) ([]HostProject, error)
	EnsureProject(ctx context.Context, creds HostCredentials, name string) (HostProject, error)
}

// ErrHostKeyRefused means the host would not accept the credential. Its text
// is safe to show; host error bodies are never copied into it.
var ErrHostKeyRefused = errors.New("the host refused the API key")

// ErrHostProjectMissing means the host account has no project of that name.
var ErrHostProjectMissing = errors.New("the host project does not exist")

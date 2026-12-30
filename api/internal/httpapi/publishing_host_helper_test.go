package httpapi_test

import (
	"context"
	"errors"

	"gocms/api/internal/deploy"
)

// testPublishingHost accepts the one test key and otherwise behaves as a host
// refusing its credential. It stands in for the outside service in route tests.
type testPublishingHost struct{}

func (testPublishingHost) Kind() string { return "cloudflare" }

func (testPublishingHost) Test(_ context.Context, creds deploy.HostCredentials) (deploy.HostTestResult, error) {
	if creds.Token != "good-key" && creds.Token != "replacement-key" && creds.Token != "read-key" {
		return deploy.HostTestResult{}, deploy.ErrHostKeyRefused
	}
	return deploy.HostTestResult{ProjectReachable: creds.Project != ""}, nil
}

func (testPublishingHost) Projects(_ context.Context, creds deploy.HostCredentials) ([]deploy.HostProject, error) {
	if creds.Token != "good-key" && creds.Token != "replacement-key" && creds.Token != "read-key" {
		return nil, deploy.ErrHostKeyRefused
	}
	return []deploy.HostProject{{ID: "project-id", Name: "site", Address: "https://site.pages.dev", ProductionBranch: "main"}}, nil
}

func (h testPublishingHost) Project(ctx context.Context, creds deploy.HostCredentials) (deploy.HostProject, error) {
	if creds.Token != "good-key" && creds.Token != "replacement-key" && creds.Token != "read-key" {
		return deploy.HostProject{}, deploy.ErrHostKeyRefused
	}
	if creds.Project == "missing" {
		return deploy.HostProject{}, deploy.ErrHostProjectMissing
	}
	if creds.Project != "site" {
		return deploy.HostProject{}, errors.New("unknown test project")
	}
	return deploy.HostProject{ID: "project-id", Name: "site", Address: "https://site.pages.dev", ProductionBranch: "main"}, nil
}

func (testPublishingHost) TestPublish(_ context.Context, creds deploy.HostCredentials) error {
	if creds.Token == "read-key" {
		return deploy.ErrHostKeyRefused
	}
	if creds.Token != "good-key" && creds.Token != "replacement-key" {
		return deploy.ErrHostKeyRefused
	}
	return nil
}

// publishingHostTestHook runs a test change inside the host call, where a
// remote credential check gives a concurrent change its window.
type publishingHostTestHook struct {
	deploy.Host
	beforeTest func()
}

func (h publishingHostTestHook) Test(ctx context.Context, creds deploy.HostCredentials) (deploy.HostTestResult, error) {
	if h.beforeTest != nil {
		h.beforeTest()
	}
	return h.Host.Test(ctx, creds)
}

// countingPublishHost records upload-permission checks the route makes.
type countingPublishHost struct {
	deploy.Host
	publishChecks int
}

func (h *countingPublishHost) TestPublish(ctx context.Context, creds deploy.HostCredentials) error {
	h.publishChecks++
	return h.Host.TestPublish(ctx, creds)
}

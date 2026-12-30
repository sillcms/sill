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
	if creds.Token != "good-key" && creds.Token != "replacement-key" {
		return deploy.HostTestResult{}, deploy.ErrHostKeyRefused
	}
	return deploy.HostTestResult{ProjectReachable: creds.Project != ""}, nil
}

func (testPublishingHost) Projects(_ context.Context, creds deploy.HostCredentials) ([]deploy.HostProject, error) {
	if creds.Token != "good-key" && creds.Token != "replacement-key" {
		return nil, deploy.ErrHostKeyRefused
	}
	return []deploy.HostProject{{ID: "project-id", Name: "site", Address: "https://site.pages.dev", ProductionBranch: "main"}}, nil
}

func (h testPublishingHost) EnsureProject(ctx context.Context, creds deploy.HostCredentials, name string) (deploy.HostProject, error) {
	if creds.Token != "good-key" && creds.Token != "replacement-key" {
		return deploy.HostProject{}, deploy.ErrHostKeyRefused
	}
	if name == "missing" {
		return deploy.HostProject{}, deploy.ErrHostProjectMissing
	}
	if name != "site" {
		return deploy.HostProject{}, errors.New("unknown test project")
	}
	return deploy.HostProject{ID: "project-id", Name: "site", Address: "https://site.pages.dev", ProductionBranch: "main"}, nil
}

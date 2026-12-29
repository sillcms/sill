package one

import (
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBuildPartsStartsDatabaseRendererAPIAndAdminInOrder(t *testing.T) {
	dataDir := t.TempDir()
	layout := ContainerLayout{
		DataDir:           dataDir,
		WebDir:            "/opt/sill/web",
		AdminDir:          "/opt/sill/admin",
		PostgreSQLBinDir:  "/usr/lib/postgresql/17/bin",
		BunPath:           "/usr/local/bin/bun",
		NodePath:          "/usr/local/bin/node",
		ServerPath:        "/usr/local/bin/sill-server",
		SupervisorPath:    "/usr/local/bin/sill-one",
		RendererStartPath: "/opt/sill/renderer-start.mjs",
	}
	env := []string{"DATABASE_URL=postgres://cms@/cms?host=" + filepath.Join(dataDir, "postgres-run") + "&sslmode=disable"}

	parts := BuildParts(env, layout)
	gotNames := make([]string, 0, len(parts))
	for _, part := range parts {
		gotNames = append(gotNames, part.Name)
	}
	wantNames := []string{"postgres", "renderer", "api", "admin"}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("part order = %v, want %v", gotNames, wantNames)
	}
	postgres := parts[0]
	joined := strings.Join(postgres.Args, " ")
	for _, want := range []string{"-D " + filepath.Join(dataDir, "postgres"), "-k " + filepath.Join(dataDir, "postgres-run"), "-c listen_addresses="} {
		if !strings.Contains(joined, want) {
			t.Errorf("postgres args = %q, want %q", joined, want)
		}
	}
	if postgres.StopSignal != syscall.SIGINT {
		t.Errorf("postgres stop signal = %v, want SIGINT for a clean fast shutdown", postgres.StopSignal)
	}
	if postgres.ReadyTimeout < 10*time.Second {
		t.Errorf("postgres readiness timeout = %s, want at least 10s", postgres.ReadyTimeout)
	}
	renderer := parts[1]
	if renderer.Path != layout.NodePath || !slices.Equal(renderer.Args, []string{layout.RendererStartPath}) {
		t.Errorf("renderer command = %s %v", renderer.Path, renderer.Args)
	}
	if got := envValue(renderer.Env, "HOST"); got != "127.0.0.1" {
		t.Errorf("renderer HOST = %q, want 127.0.0.1", got)
	}
	if got := envValue(renderer.Env, "PORT"); got != "4321" {
		t.Errorf("renderer PORT = %q, want 4321", got)
	}
	api := parts[2]
	if api.Path != layout.ServerPath {
		t.Errorf("api path = %q, want %q", api.Path, layout.ServerPath)
	}
	if got := envValue(api.Env, "DATABASE_URL"); got != envValue(env, "DATABASE_URL") {
		t.Errorf("api DATABASE_URL = %q, want the local socket", got)
	}
	admin := parts[3]
	if admin.Path != layout.SupervisorPath || !slices.Equal(admin.Args, []string{"admin-listener"}) {
		t.Errorf("admin command = %s %v", admin.Path, admin.Args)
	}
	for i, part := range parts {
		if part.Ready == nil {
			t.Errorf("%s (%d) has no readiness check", part.Name, i)
		}
	}
}

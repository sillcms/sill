package one

import (
	"context"
	"os"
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
	env := []string{
		"DATABASE_URL=postgres://cms@/cms?host=" + filepath.Join(dataDir, "postgres-run") + "&sslmode=disable",
		"ONE_OPERATOR_TRUSTED_PROXIES=192.0.2.1/32",
	}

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
	if postgres.ReadyTimeout != 0 {
		t.Errorf("postgres readiness timeout = %s, want no timeout so readiness lasts while the process does", postgres.ReadyTimeout)
	}
	if postgres.ShutdownReserve < 4*time.Second {
		t.Errorf("postgres shutdown reserve = %s, want at least 4s", postgres.ShutdownReserve)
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
	if got := envValue(admin.Env, "ONE_OPERATOR_TRUSTED_PROXIES"); got != envValue(env, "ONE_OPERATOR_TRUSTED_PROXIES") {
		t.Errorf("admin ONE_OPERATOR_TRUSTED_PROXIES = %q, want the operator's proxies", got)
	}
	for i, part := range parts {
		if part.Ready == nil {
			t.Errorf("%s (%d) has no readiness check", part.Name, i)
		}
	}
}

func TestBuildPartsGivesAdminTheInternalFrontDoor(t *testing.T) {
	parts := BuildParts([]string{"SITE_URL=https://site.example", "ONE_SITE_ORIGIN=https://untrusted.example"}, ContainerLayout{})
	for _, part := range parts {
		if part.Name == "admin" {
			if got := envValue(part.Env, "ONE_SITE_ORIGIN"); got != "http://127.0.0.1:8080" {
				t.Fatalf("admin front door = %q, want http://127.0.0.1:8080", got)
			}
			return
		}
	}
	t.Fatal("admin part missing")
}

func TestPostgreSQLReadinessCreatesTheDatabaseOnFirstStart(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "pg_isready"), []byte(`#!/bin/sh
exit 0
`), 0o755); err != nil {
		t.Fatalf("write fake pg_isready: %v", err)
	}
	createdbArgs := filepath.Join(root, "createdb-args")
	createdb := `#!/bin/sh
printf '%s\n' "$@" > '` + createdbArgs + `'
`
	if err := os.WriteFile(filepath.Join(binDir, "createdb"), []byte(createdb), 0o755); err != nil {
		t.Fatalf("write fake createdb: %v", err)
	}
	layout := ContainerLayout{DataDir: filepath.Join(root, "data"), PostgreSQLBinDir: binDir}
	parts := BuildParts(nil, layout)

	if err := parts[0].Ready(context.Background()); err != nil {
		t.Fatalf("postgres readiness: %v", err)
	}
	got := readFile(t, createdbArgs)
	want := "-h\n" + filepath.Join(layout.DataDir, "postgres-run") + "\n-U\ncms\ncms\n"
	if got != want {
		t.Errorf("createdb args =\n%s\nwant:\n%s", got, want)
	}
}

func TestPostgreSQLReadinessCreatesAMissingDatabaseOnEveryStart(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "pg_isready"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake pg_isready: %v", err)
	}
	createdbArgs := filepath.Join(root, "createdb-args")
	createdb := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + createdbArgs + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "createdb"), []byte(createdb), 0o755); err != nil {
		t.Fatalf("write fake createdb: %v", err)
	}
	layout := ContainerLayout{DataDir: filepath.Join(root, "data"), PostgreSQLBinDir: binDir}
	postgresDir := filepath.Join(layout.DataDir, "postgres")
	if err := os.MkdirAll(postgresDir, 0o700); err != nil {
		t.Fatalf("mkdir initialized postgres directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(postgresDir, "PG_VERSION"), []byte("17\n"), 0o600); err != nil {
		t.Fatalf("write PG_VERSION: %v", err)
	}
	parts := BuildParts(nil, layout)

	if err := parts[0].Ready(context.Background()); err != nil {
		t.Fatalf("postgres readiness on a subsequent start: %v", err)
	}
	got := readFile(t, createdbArgs)
	want := "-h\n" + filepath.Join(layout.DataDir, "postgres-run") + "\n-U\ncms\ncms\n"
	if got != want {
		t.Fatalf("createdb args on a subsequent start =\n%s\nwant:\n%s", got, want)
	}
}

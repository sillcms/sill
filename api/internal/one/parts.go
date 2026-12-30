package one

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"gocms/api/internal/deploy"
)

// ContainerLayout locates the programs and files inside the one-container image.
type ContainerLayout struct {
	DataDir           string
	WebDir            string
	AdminDir          string
	PostgreSQLBinDir  string
	BunPath           string
	NodePath          string
	ServerPath        string
	SupervisorPath    string
	RendererStartPath string
}

// BuildParts returns the long-running container programs in start order.
func BuildParts(environ []string, layout ContainerLayout) []Part {
	postgresData := filepath.Join(layout.DataDir, "postgres")
	postgresRun := filepath.Join(layout.DataDir, "postgres-run")
	return []Part{
		{
			Name: "postgres",
			Path: filepath.Join(layout.PostgreSQLBinDir, "postgres"),
			Args: []string{
				"-D", postgresData,
				"-k", postgresRun,
				"-c", "listen_addresses=",
				"-c", "unix_socket_permissions=0700",
			},
			Ready: func(ctx context.Context) error {
				if err := waitPostgreSQL(ctx, layout.PostgreSQLBinDir, postgresRun); err != nil {
					return err
				}
				return createCMSDatabase(ctx, layout.PostgreSQLBinDir, postgresRun)
			},
			StopSignal:      syscall.SIGINT,
			ShutdownReserve: 4 * time.Second,
		},
		{
			Name: "renderer",
			Path: layout.NodePath,
			Args: []string{layout.RendererStartPath},
			Dir:  layout.WebDir,
			Env: mergeEnv(deploy.StaticBuildEnviron(environ), []string{
				"HOST=127.0.0.1",
				"PORT=4321",
				"NODE_ENV=production",
			}),
			Ready: func(ctx context.Context) error {
				return waitTCP(ctx, "127.0.0.1:4321")
			},
			ReadyTimeout: 20 * time.Second,
		},
		{
			Name: "api",
			Path: layout.ServerPath,
			Env:  environ,
			Ready: func(ctx context.Context) error {
				return waitHTTP(ctx, "http://127.0.0.1:8795/healthz")
			},
			ReadyTimeout: 60 * time.Second,
		},
		{
			Name: "admin",
			Path: layout.SupervisorPath,
			Args: []string{"admin-listener"},
			Env: []string{
				"ONE_ADMIN_ROOT=" + layout.AdminDir,
				"ONE_API_ORIGIN=http://127.0.0.1:8795",
				"ONE_SITE_ORIGIN=http://127.0.0.1:8080",
				"ONE_OPERATOR_TRUSTED_PROXIES=" + envValue(environ, "ONE_OPERATOR_TRUSTED_PROXIES"),
			},
			Ready: func(ctx context.Context) error {
				return waitTCP(ctx, "127.0.0.1:8090")
			},
			ReadyTimeout: 10 * time.Second,
		},
	}
}

func createCMSDatabase(ctx context.Context, binDir, socketDir string) error {
	cmd := exec.CommandContext(ctx, filepath.Join(binDir, "createdb"), "-h", socketDir, "-U", "cms", "cms")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if bytes.Contains(stderr.Bytes(), []byte("already exists")) {
			return nil
		}
		return fmt.Errorf("create cms database: %w", err)
	}
	return nil
}

func waitPostgreSQL(ctx context.Context, binDir, socketDir string) error {
	return poll(ctx, func(ctx context.Context) bool {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		cmd := exec.CommandContext(probe, filepath.Join(binDir, "pg_isready"), "-h", socketDir, "-U", "cms", "-d", "postgres")
		return cmd.Run() == nil
	})
}

func waitTCP(ctx context.Context, address string) error {
	return poll(ctx, func(ctx context.Context) bool {
		dialer := net.Dialer{Timeout: 500 * time.Millisecond}
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})
}

func waitHTTP(ctx context.Context, url string) error {
	client := &http.Client{Timeout: time.Second}
	return poll(ctx, func(ctx context.Context) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
}

func poll(ctx context.Context, ready func(context.Context) bool) error {
	for {
		if ready(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

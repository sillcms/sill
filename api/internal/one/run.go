package one

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"
)

// RunContainer prepares the data volume, builds the runtime renderer and
// supervises the container's programs. Its exit code is the container's.
func RunContainer(ctx context.Context, layout ContainerLayout, environ []string, stdout, stderr io.Writer) int {
	env, err := PrepareEnvironment(environ, layout.DataDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sill-one: %v\n", err)
		return 2
	}
	postgresLayout := PostgreSQLLayout{
		DataDir:   filepath.Join(layout.DataDir, "postgres"),
		SocketDir: filepath.Join(layout.DataDir, "postgres-run"),
		BinDir:    layout.PostgreSQLBinDir,
	}
	initialized, err := PreparePostgreSQL(ctx, postgresLayout, stdout, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sill-one: %v\n", err)
		return 1
	}
	renderer := RendererLayout{
		BunPath:   layout.BunPath,
		WebDir:    layout.WebDir,
		OutputDir: filepath.Join(layout.DataDir, "renderer-dist"),
		CacheDir:  filepath.Join(layout.DataDir, "renderer-cache"),
	}
	if err := BuildRenderer(ctx, renderer, env, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "sill-one: %v\n", err)
		return 1
	}
	return (&Supervisor{
		Parts:           BuildParts(env, layout, initialized),
		ShutdownTimeout: 8 * time.Second,
		Stdout:          stdout,
		Stderr:          stderr,
	}).Run(ctx)
}

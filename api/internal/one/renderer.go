package one

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"gocms/api/internal/deploy"
)

// RendererLayout locates the site source and the runtime renderer build.
type RendererLayout struct {
	BunPath   string
	WebDir    string
	OutputDir string
	CacheDir  string
}

// BuildRenderer compiles the server renderer with the operator's runtime site
// settings. The image carries the dependencies; the build downloads nothing.
func BuildRenderer(ctx context.Context, layout RendererLayout, environ []string, stdout, stderr io.Writer) error {
	for _, dir := range []string{layout.OutputDir, layout.CacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("renderer directory: %w", err)
		}
	}
	buildCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, layout.BunPath, "run", "build")
	cmd.Dir = layout.WebDir
	cmd.Env = mergeEnv(deploy.StaticBuildEnviron(environ), []string{
		"OUTPUT=server",
		"ASTRO_OUT_DIR=" + layout.OutputDir,
		"ASTRO_CACHE_DIR=" + layout.CacheDir,
		"NODE_ENV=production",
		"ASTRO_TELEMETRY_DISABLED=1",
	})
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build renderer: %w", err)
	}
	if _, err := os.Stat(filepath.Join(layout.OutputDir, "server", "entry.mjs")); err != nil {
		return fmt.Errorf("renderer build output: %w", err)
	}
	modules := filepath.Join(layout.OutputDir, "node_modules")
	if err := os.RemoveAll(modules); err != nil {
		return fmt.Errorf("replace renderer node_modules link: %w", err)
	}
	if err := os.Symlink(filepath.Join(layout.WebDir, "node_modules"), modules); err != nil {
		return fmt.Errorf("link renderer node_modules: %w", err)
	}
	return nil
}

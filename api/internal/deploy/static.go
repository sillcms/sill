package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

const staticBuildLockKey int64 = 0x676f636d737462

// StaticPublisher rebuilds the whole Astro site and atomically publishes the
// newest successful output through STATIC_OUTPUT_DIR/current.
type StaticPublisher struct {
	Pool      *pgxpool.Pool
	OutputDir string
	WebDir    string
	BuildCmd  string
	Timeout   time.Duration
	APIURL    string
	// RendererOrigin is the origin the renderer serves on, for rewriting its media links.
	RendererOrigin string
	// Media reads the uploads a finished build uses. Nil leaves media out of the build.
	Media storage.Driver
	// BuildProgress receives the count of pages finished while the build runs.
	BuildProgress func(int)
	// Active reports whether the site is in static mode; when it is set and
	// reports false, a publish builds nothing and takes the last build out of
	// service.
	Active ModeReader
}

// ModeReader reports whether the site is in static mode. It reads through q, so a
// caller inside a transaction needs no second connection.
type ModeReader func(ctx context.Context, q RowQuerier) (bool, error)

// RowQuerier is the pool or a transaction.
type RowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (p *StaticPublisher) buildTimeout() time.Duration {
	if p.Timeout <= 0 {
		return 10 * time.Minute
	}
	return p.Timeout
}

func (p *StaticPublisher) Publish(ctx context.Context, event PublishEvent) error {
	if event.PathsOnly() {
		return nil
	}
	outputDir, err := filepath.Abs(staticValueOr(p.OutputDir, "./data/site"))
	if err != nil {
		return fmt.Errorf("static build output dir: %w", err)
	}
	if p.Active != nil {
		var active bool
		var err error
		if event.static != nil {
			active, err = event.static.active, event.static.err
		} else {
			active, err = p.Active(ctx, p.Pool)
		}
		if err != nil {
			return fmt.Errorf("static build: read render mode: %w", err)
		}
		if !active {
			return p.retireIfLive(ctx, outputDir)
		}
	}
	if p.Pool == nil {
		return errors.New("static build: database pool is not configured")
	}
	webDir := staticValueOr(p.WebDir, "../web")
	buildCmd := staticValueOr(p.BuildCmd, "bun run build")
	timeout := p.buildTimeout()
	apiURL := staticValueOr(p.APIURL, "http://localhost:8795")
	rendererOrigin := staticValueOr(p.RendererOrigin, "http://localhost:4321")

	if !event.buildLocked {
		lock, err := db.LockSession(ctx, p.Pool, staticBuildLockKey)
		if err != nil {
			return fmt.Errorf("static build lock: %w", err)
		}
		defer db.CloseSession(lock)
	}

	buildsDir := filepath.Join(outputDir, "builds")
	if event.retryOf != 0 && event.pagesConfigured && failedPagesBuildReusable(outputDir, event.pagesProject, event.pagesSiteURL, event.retryOf) {
		event.report.setStaticSucceeded()
		return nil
	}
	if err := os.MkdirAll(buildsDir, 0o755); err != nil {
		return fmt.Errorf("static build output dir: %w", err)
	}
	id := uuid.NewString()[:8]
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + id
	buildDir := filepath.Join(buildsDir, name)

	imageCache := filepath.Join(outputDir, "astro-cache")
	// The build lock covers the report too. One left by a build that was cut
	// short must not name a page of this build.
	reportPath := filepath.Join(outputDir, buildReportName)
	if err := os.RemoveAll(reportPath); err != nil {
		return fmt.Errorf("remove the last build report: %w", err)
	}
	defer func() { _ = os.RemoveAll(reportPath) }()
	buildCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, "sh", "-c", buildCmd)
	cmd.Dir = webDir
	mediaCopied := ""
	if p.Media != nil {
		mediaCopied = "1"
	}
	buildEnv := staticEnvWith(staticBuildEnviron(os.Environ()), map[string]string{
		"OUTPUT":            "static",
		"CMS_API_URL":       apiURL,
		"ASTRO_OUT_DIR":     buildDir,
		"RENDER_ORIGIN_URL": rendererOrigin,
		// Lets the pages address uploads in the export, which only this
		// publisher copies there.
		"STATIC_MEDIA_COPIED": mediaCopied,
		// Outside builds/, so the images Astro converted for one build are
		// reused by the next instead of encoded again.
		"ASTRO_CACHE_DIR":    imageCache,
		"ASTRO_BUILD_REPORT": reportPath,
	})
	cmd.Env = buildEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	progress := &buildProgress{onDone: p.BuildProgress}
	// One writer for both streams, so exec writes from one goroutine.
	cmd.Stdout = progress
	cmd.Stderr = progress

	runErr := cmd.Run()
	progress.finish()
	if runErr == nil {
		runErr = checkStaticBuildOutput(buildDir)
	}
	if runErr == nil && p.Media != nil {
		runErr = copyStaticBuildMedia(buildCtx, p.Media, buildDir, staticMediaOrigins(buildEnv, apiURL, rendererOrigin))
	}
	if runErr != nil {
		removeErr := os.RemoveAll(buildDir)
		base := staticBuildFailure(runErr, buildCtx.Err(), timeout)
		if removeErr != nil {
			base = errors.Join(base, fmt.Errorf("remove partial static build: %w", removeErr))
		}
		event.report.setPages(nil, &progress.done)
		return &BuildError{
			TimedOut: errors.Is(buildCtx.Err(), context.DeadlineExceeded),
			Page:     failedPage(reportPath),
			err:      base,
		}
	}
	event.report.setPages(&progress.done, &progress.done)
	if p.Active != nil {
		// The site can have gone live during the build.
		active, err := p.Active(ctx, p.Pool)
		if err != nil {
			_ = os.RemoveAll(buildDir)
			return fmt.Errorf("static build: read render mode: %w", err)
		}
		if !active {
			_ = os.RemoveAll(buildDir)
			return retireStaticBuild(outputDir)
		}
	}

	current := filepath.Join(outputDir, "current")
	tmpLink := filepath.Join(outputDir, ".current-"+id)
	_ = os.Remove(tmpLink)
	if err := os.Symlink(buildDir, tmpLink); err != nil {
		_ = os.RemoveAll(buildDir)
		return fmt.Errorf("static build publish link: %w", err)
	}
	if err := os.Rename(tmpLink, current); err != nil {
		_ = os.Remove(tmpLink)
		_ = os.RemoveAll(buildDir)
		return fmt.Errorf("static build publish current: %w", err)
	}
	// The new site is already live; a failed prune must not mark the deploy failed and rebuild it.
	if err := pruneStaticBuilds(buildsDir, 3); err != nil {
		slog.Warn("prune static builds", "err", err)
	}
	if err := pruneImageCache(filepath.Join(imageCache, "assets"), filepath.Join(buildDir, "_astro")); err != nil {
		slog.Warn("prune static image cache", "err", err)
	}
	event.report.setStaticSucceeded()
	return nil
}

// retireIfLive waits for a build that is running, which can have read the mode
// before the switch to live, and retires the last build. The site can be static
// again by then, with a build that has to stay.
func (p *StaticPublisher) retireIfLive(ctx context.Context, outputDir string) error {
	if p.Pool == nil {
		return errors.New("static build: database pool is not configured")
	}
	lock, err := db.LockSession(ctx, p.Pool, staticBuildLockKey)
	if err != nil {
		return fmt.Errorf("static build lock: %w", err)
	}
	defer db.CloseSession(lock)
	active, err := p.Active(ctx, p.Pool)
	if err != nil {
		return fmt.Errorf("static build: read render mode: %w", err)
	}
	if active {
		return nil
	}
	return retireStaticBuild(outputDir)
}

// retireStaticBuild takes the last build out of service. It holds pages that
// may be changed or unpublished while the site is live, and a switch back to
// static would serve them until the next build is done.
func retireStaticBuild(outputDir string) error {
	if err := os.Remove(filepath.Join(outputDir, "current")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("retire static build: %w", err)
	}
	return nil
}

// pruneImageCache removes converted images the latest build no longer uses,
// such as copies of deleted media. Astro names a cached copy, and its .json
// metadata, after the file it writes to _astro/.
func pruneImageCache(cacheDir, assetsDir string) error {
	entries, err := os.ReadDir(cacheDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".json")
		if _, err := os.Stat(filepath.Join(assetsDir, name)); errors.Is(err, fs.ErrNotExist) {
			if err := os.RemoveAll(filepath.Join(cacheDir, entry.Name())); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// The build runs third-party npm code, so it gets an allow-list of exact names
// from the server environment: a denylist or a prefix would leak secrets such
// as NODE_AUTH_TOKEN that nobody listed.
var buildEnvNames = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "TZ": true,
	"NODE_ENV": true, "NODE_EXTRA_CA_CERTS": true, "BUN_INSTALL": true, "ASTRO_TELEMETRY_DISABLED": true,
	"CMS_API_URL": true, "ASTRO_OUT_DIR": true, "RENDER_ORIGIN_URL": true,
	"CMS_MEDIA_URL": true, "MEDIA_PUBLIC_URL": true, "MEDIA_S3_PREFIX": true,
	"SITE_URL": true, "PUBLIC_INTERACTIVE_ORIGIN": true, "SITE_NAME": true, "SITE_DESCRIPTION": true, "SITE_LOGO_URL": true,
	"SITE_NOINDEX": true, "SITE_THEME": true, "SITE_TWITTER": true,
	"SITE_AI_SEARCH": true, "SITE_AI_INPUT": true, "SITE_AI_TRAIN": true,
}

// StaticBuildEnviron keeps only the non-secret settings a site build may read.
func StaticBuildEnviron(environ []string) []string {
	return staticBuildEnviron(environ)
}

func staticBuildEnviron(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if buildEnvNames[name] {
			out = append(out, kv)
		}
	}
	return out
}

func staticValueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func checkStaticBuildOutput(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read static build output: %w", err)
	}
	if len(entries) == 0 {
		return errors.New("static build output is empty")
	}
	return nil
}

func staticBuildFailure(runErr, ctxErr error, timeout time.Duration) error {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return fmt.Errorf("static build timed out after %s: %w", timeout, runErr)
	}
	return fmt.Errorf("static build failed: %w", runErr)
}

func pruneStaticBuilds(buildsDir string, keep int) error {
	entries, err := os.ReadDir(buildsDir)
	if err != nil {
		return err
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	var errs []error
	for i, name := range names {
		if i < keep {
			continue
		}
		buildDir := filepath.Join(buildsDir, name)
		if err := os.RemoveAll(buildDir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func staticEnvWith(base []string, values map[string]string) []string {
	out := make([]string, 0, len(base)+len(values))
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if _, replace := values[key]; !replace {
			out = append(out, item)
		}
	}
	for _, key := range []string{"OUTPUT", "CMS_API_URL", "ASTRO_OUT_DIR", "RENDER_ORIGIN_URL", "STATIC_MEDIA_COPIED", "ASTRO_CACHE_DIR", "ASTRO_BUILD_REPORT"} {
		out = append(out, key+"="+values[key])
	}
	return out
}

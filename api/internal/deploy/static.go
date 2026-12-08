package deploy

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const staticBuildLockKey int64 = 0x676f636d737462

// StaticPublisher rebuilds the whole Astro site and atomically publishes the
// newest successful output through STATIC_OUTPUT_DIR/current.
type StaticPublisher struct {
	Pool        *pgxpool.Pool
	OutputDir   string
	WebDir      string
	BuildCmd    string
	Timeout     time.Duration
	APIURL      string
	PublicToken string
}

func (p *StaticPublisher) buildTimeout() time.Duration {
	if p.Timeout <= 0 {
		return 10 * time.Minute
	}
	return p.Timeout
}

func (p *StaticPublisher) Publish(ctx context.Context, _ PublishEvent) error {
	if p.Pool == nil {
		return errors.New("static build: database pool is not configured")
	}
	outputDir, err := filepath.Abs(staticValueOr(p.OutputDir, "./data/site"))
	if err != nil {
		return fmt.Errorf("static build output dir: %w", err)
	}
	webDir := staticValueOr(p.WebDir, "../web")
	buildCmd := staticValueOr(p.BuildCmd, "bun run build")
	timeout := p.buildTimeout()
	apiURL := staticValueOr(p.APIURL, "http://localhost:8795")

	conn, err := p.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("static build lock: %w", err)
	}
	defer conn.Release()
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, staticBuildLockKey)
		cancel()
	}()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, staticBuildLockKey); err != nil {
		return fmt.Errorf("static build lock: %w", err)
	}

	buildsDir := filepath.Join(outputDir, "builds")
	if err := os.MkdirAll(buildsDir, 0o755); err != nil {
		return fmt.Errorf("static build output dir: %w", err)
	}
	id := uuid.NewString()[:8]
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + id
	buildDir := filepath.Join(buildsDir, name)

	buildCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, "sh", "-c", buildCmd)
	cmd.Dir = webDir
	cmd.Env = staticEnvWith(staticBuildEnviron(os.Environ()), map[string]string{
		"OUTPUT":           "static",
		"CMS_API_URL":      apiURL,
		"CMS_PUBLIC_TOKEN": p.PublicToken,
		"ASTRO_OUT_DIR":    buildDir,
	})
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
	output := &staticTailBuffer{limit: 64 << 10}
	cmd.Stdout = output
	cmd.Stderr = output

	runErr := cmd.Run()
	if runErr == nil {
		runErr = checkStaticBuildOutput(buildDir)
	}
	if runErr != nil {
		removeErr := os.RemoveAll(buildDir)
		buildOutput := output.String()
		buildOutput = redactStaticToken(buildOutput, p.PublicToken)
		base := staticBuildFailure(runErr, buildCtx.Err(), timeout, buildOutput)
		if removeErr != nil {
			return errors.Join(base, fmt.Errorf("remove partial static build: %w", removeErr))
		}
		return base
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
	return nil
}

// The build runs third-party npm code, so it gets an allow-list of exact names
// from the server environment: a denylist or a prefix would leak secrets such
// as NODE_AUTH_TOKEN that nobody listed.
var buildEnvNames = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "TZ": true,
	"NODE_ENV": true, "NODE_EXTRA_CA_CERTS": true, "BUN_INSTALL": true, "ASTRO_TELEMETRY_DISABLED": true,
	"CMS_PUBLIC_TOKEN": true, "CMS_API_URL": true, "ASTRO_OUT_DIR": true,
	"CMS_MEDIA_URL": true, "MEDIA_PUBLIC_URL": true,
	"SITE_URL": true, "SITE_NAME": true, "SITE_DESCRIPTION": true, "SITE_LOGO_URL": true,
	"SITE_NOINDEX": true, "SITE_THEME": true, "SITE_TWITTER": true,
	"SITE_AI_SEARCH": true, "SITE_AI_INPUT": true, "SITE_AI_TRAIN": true,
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

var percentEscape = regexp.MustCompile(`%[0-9a-fA-F]{2}`)

// redactStaticToken replaces the token itself, then drops every line that
// still holds any 8-character run of the token or of its URL-escaped or
// base64 forms, or 16 digits of its hex form: build tools print tokens truncated, inside URLs and inside
// Basic auth headers, where the base64 alignment depends on what precedes it.
func redactStaticToken(output, token string) string {
	if token == "" {
		return output
	}
	output = strings.ReplaceAll(output, token, "[redacted]")
	forms := []string{token, url.QueryEscape(token), url.PathEscape(token)}
	for shift := 0; shift < 3; shift++ {
		encoded := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(":", shift) + token))
		// Drop the characters that also encode the preceding bytes or padding.
		start, end := (shift*4+2)/3, len(encoded)-4
		if end > start {
			forms = append(forms, encoded[start:end])
			urlSafe := strings.NewReplacer("+", "-", "/", "_").Replace(encoded[start:end])
			forms = append(forms, urlSafe)
		}
	}
	hexed := hex.EncodeToString([]byte(token))
	var fragments []string
	for _, f := range []struct {
		forms  []string
		window int
	}{{forms, 8}, {[]string{hexed, strings.ToUpper(hexed)}, 16}} {
		for _, form := range f.forms {
			if len(form) <= f.window {
				fragments = append(fragments, form)
				continue
			}
			for i := 0; i+f.window <= len(form); i++ {
				fragments = append(fragments, form[i:i+f.window])
			}
		}
	}
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		// url escapes are uppercase, but decoders accept either case.
		line = percentEscape.ReplaceAllStringFunc(line, strings.ToUpper)
		for _, fragment := range fragments {
			if strings.Contains(line, fragment) {
				lines[i] = "[redacted line]"
				break
			}
		}
	}
	return strings.Join(lines, "\n")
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

func staticBuildFailure(runErr, ctxErr error, timeout time.Duration, output string) error {
	output = strings.TrimSpace(output)
	var prefix string
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		prefix = fmt.Sprintf("static build timed out after %s: %v", timeout, runErr)
	} else {
		prefix = fmt.Sprintf("static build failed: %v", runErr)
	}
	if output == "" {
		return errors.New(prefix)
	}
	return fmt.Errorf("%s\n%s", prefix, output)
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
		if err := os.RemoveAll(filepath.Join(buildsDir, name)); err != nil {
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
	for _, key := range []string{"OUTPUT", "CMS_API_URL", "CMS_PUBLIC_TOKEN", "ASTRO_OUT_DIR"} {
		out = append(out, key+"="+values[key])
	}
	return out
}

type staticTailBuffer struct {
	limit int
	mu    sync.Mutex
	data  []byte
}

func (b *staticTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > b.limit {
		b.data = append([]byte(nil), b.data[len(b.data)-b.limit:]...)
	}
	return len(p), nil
}

func (b *staticTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
}

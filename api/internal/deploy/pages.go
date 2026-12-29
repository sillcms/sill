package deploy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// PagesPublisher uploads the newest static build to Cloudflare Pages.
type PagesPublisher struct {
	OutputDir string
	WebDir    string
	Command   string
	AccountID string
	Token     string
	Project   string
	Branch    string
	Timeout   time.Duration
	// Active reports whether the site is in static mode.
	Active ModeReader
}

func (p *PagesPublisher) Publish(ctx context.Context, event PublishEvent) error {
	if event.PathsOnly() {
		return nil
	}
	if event.report != nil && !event.report.staticSucceeded {
		return nil
	}
	if p.Active != nil {
		var active bool
		var err error
		if event.static != nil {
			active, err = event.static.active, event.static.err
		} else {
			active, err = p.Active(ctx, nil)
		}
		if err != nil {
			return fmt.Errorf("pages upload: read render mode: %w", err)
		}
		if !active {
			return nil
		}
	}
	outputDir, err := filepath.Abs(staticValueOr(p.OutputDir, "./data/site"))
	if err != nil {
		return fmt.Errorf("pages upload output dir: %w", err)
	}
	buildDir, err := filepath.EvalSymlinks(filepath.Join(outputDir, "current"))
	if err != nil {
		return withReason(ReasonOther, fmt.Errorf("pages upload: no current static build: %w", err))
	}
	if err := checkPagesBuildLimits(buildDir); err != nil {
		return recordPagesFailure(outputDir, p.Project, ReasonPagesTooLarge, err)
	}
	branch := staticValueOr(p.Branch, "main")
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	outputFile, err := os.CreateTemp("", "wrangler-output-*.ndjson")
	if err != nil {
		return fmt.Errorf("pages upload output file: %w", err)
	}
	outputPath := outputFile.Name()
	if err := outputFile.Close(); err != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("pages upload output file: %w", err)
	}
	if err := os.Remove(outputPath); err != nil {
		return fmt.Errorf("pages upload output file: %w", err)
	}
	defer func() { _ = os.Remove(outputPath) }()

	uploadCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := p.Command
	if command == "" {
		command = filepath.Join(staticValueOr(p.WebDir, "../web"), "node_modules", ".bin", "wrangler")
	}
	cmd := exec.CommandContext(uploadCtx, command, "pages", "deploy", buildDir, "--project-name", p.Project, "--branch", branch)
	cmd.Dir = staticValueOr(p.WebDir, "../web")
	cmd.Env = pagesUploadEnviron(os.Environ(), map[string]string{
		"CLOUDFLARE_ACCOUNT_ID":     p.AccountID,
		"CLOUDFLARE_API_TOKEN":      p.Token,
		"WRANGLER_OUTPUT_FILE_PATH": outputPath,
		"WRANGLER_SEND_METRICS":     "false",
		"CI":                        "true",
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
	stdout := &limitedBuffer{limit: 64 * 1024}
	stderr := &limitedBuffer{limit: 64 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		logPagesUploadOutput(ctx, stdout.String()+stderr.String(), p.Token, p.AccountID)
		if errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
			return recordPagesFailure(outputDir, p.Project, ReasonPagesTimedOut,
				withReason(ReasonPagesTimedOut, fmt.Errorf("pages upload timed out after %s: %w", timeout, err)))
		}
		reason := classifyPagesFailure(readWranglerOutput(outputPath))
		return recordPagesFailure(outputDir, p.Project, reason,
			withReason(reason, fmt.Errorf("pages upload failed: %w", err)))
	}
	if !pagesDeploySucceeded(outputPath) {
		return recordPagesFailure(outputDir, p.Project, ReasonPagesFailed,
			withReason(ReasonPagesFailed, errors.New("pages upload finished without a deployment result")))
	}
	if err := writePagesState(outputDir, pagesState{
		Project:    p.Project,
		URL:        "https://" + p.Project + ".pages.dev",
		UploadedAt: time.Now().UTC(),
	}); err != nil {
		return withReason(ReasonOther, fmt.Errorf("record pages upload: %w", err))
	}
	return nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if room > 0 {
		if len(p) > room {
			_, _ = b.buf.Write(p[:room])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func logPagesUploadOutput(ctx context.Context, output, token, accountID string) {
	if token != "" {
		output = strings.ReplaceAll(output, token, "[redacted]")
	}
	if accountID != "" {
		output = strings.ReplaceAll(output, accountID, "[redacted]")
	}
	if output != "" {
		slog.ErrorContext(ctx, "pages upload output", "event", "deploy.pages_upload_output", "output", output)
	}
}

var pagesEnvNames = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "TZ": true,
	"NODE_EXTRA_CA_CERTS": true,
}

func pagesUploadEnviron(environ []string, values map[string]string) []string {
	out := make([]string, 0, len(environ)+len(values))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if pagesEnvNames[name] {
			out = append(out, kv)
		}
	}
	for name, value := range values {
		out = append(out, name+"="+value)
	}
	return out
}

const (
	pagesMaxFiles    = 20000
	pagesMaxFileSize = 25 * 1024 * 1024
)

func checkPagesBuildLimits(buildDir string) error {
	files := 0
	return filepath.WalkDir(buildDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		files++
		if files > pagesMaxFiles {
			rel, relErr := filepath.Rel(buildDir, path)
			if relErr != nil {
				rel = entry.Name()
			}
			return withReason(ReasonPagesTooLarge, fmt.Errorf("pages upload file %s is over the 20,000 file limit", rel))
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && info.Size() > pagesMaxFileSize {
			rel, relErr := filepath.Rel(buildDir, path)
			if relErr != nil {
				rel = entry.Name()
			}
			return withReason(ReasonPagesTooLarge, fmt.Errorf("pages upload file %s is over the 25 MiB file limit", rel))
		}
		return nil
	})
}

type wranglerOutputEntry struct {
	Type         string `json:"type"`
	PagesProject string `json:"pages_project"`
	URL          string `json:"url"`
	Message      string `json:"message"`
}

func readWranglerOutput(path string) []wranglerOutputEntry {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var entries []wranglerOutputEntry
	for scanner.Scan() {
		var entry wranglerOutputEntry
		if json.Unmarshal(scanner.Bytes(), &entry) == nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func pagesDeploySucceeded(path string) bool {
	for _, entry := range readWranglerOutput(path) {
		if entry.Type == "pages-deploy" && entry.URL != "" {
			return true
		}
	}
	return false
}

func classifyPagesFailure(entries []wranglerOutputEntry) string {
	message := ""
	for _, entry := range entries {
		if entry.Type == "command-failed" {
			message += "\n" + entry.Message
		}
	}
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(message, "CLOUDFLARE_API_TOKEN") || strings.Contains(message, "Not logged in") || strings.Contains(lower, "authentication"):
		return ReasonPagesNotSignedIn
	case strings.Contains(lower, "pages project") && strings.Contains(lower, "does not exist"):
		return ReasonPagesProjectMissing
	default:
		return ReasonPagesFailed
	}
}

func recordPagesFailure(outputDir, project, reason string, publishErr error) error {
	state, _ := ReadPagesState(outputDir, project)
	var uploadedAt time.Time
	if state.UploadedAt != nil {
		uploadedAt = *state.UploadedAt
	}
	writeErr := writePagesState(outputDir, pagesState{
		Project: project, URL: state.URL, UploadedAt: uploadedAt, Failure: reason,
	})
	if writeErr != nil {
		return errors.Join(publishErr, fmt.Errorf("record pages upload failure: %w", writeErr))
	}
	return publishErr
}

// PagesState is the last Cloudflare Pages upload result the admin may show.
type PagesState struct {
	Project    string     `json:"project"`
	URL        string     `json:"url"`
	UploadedAt *time.Time `json:"uploaded_at,omitempty"`
	Failure    string     `json:"failure"`
}

type pagesStateFile struct {
	Project    string     `json:"project"`
	URL        string     `json:"url"`
	UploadedAt *time.Time `json:"uploaded_at,omitempty"`
	Failure    string     `json:"failure"`
}

type pagesState struct {
	Project    string
	URL        string
	UploadedAt time.Time
	Failure    string
}

const pagesStateName = "pages-upload.json"

func writePagesState(outputDir string, state pagesState) error {
	var uploadedAt *time.Time
	if !state.UploadedAt.IsZero() {
		uploadedAt = &state.UploadedAt
	}
	body, err := json.Marshal(pagesStateFile{
		Project: state.Project, URL: state.URL, UploadedAt: uploadedAt, Failure: state.Failure,
	})
	if err != nil {
		return err
	}
	path := filepath.Join(outputDir, pagesStateName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadPagesState returns the last upload result for project, or the zero
// state when none belongs to it.
func ReadPagesState(outputDir, project string) (PagesState, error) {
	body, err := os.ReadFile(filepath.Join(outputDir, pagesStateName))
	if errors.Is(err, os.ErrNotExist) {
		return PagesState{}, nil
	}
	if err != nil {
		return PagesState{}, err
	}
	var state pagesStateFile
	if err := json.Unmarshal(body, &state); err != nil {
		return PagesState{}, err
	}
	if state.Project != project {
		return PagesState{}, nil
	}
	return PagesState(state), nil
}

package deploy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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
	SiteURL   string
	Timeout   time.Duration
	// Active reports whether the site is in static mode.
	Active ModeReader
}

func (p *PagesPublisher) uploadTimeout() time.Duration {
	if p.Timeout <= 0 {
		return 5 * time.Minute
	}
	return p.Timeout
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
	buildName := filepath.Base(buildDir)
	if err := checkPagesBuildLimits(buildDir); err != nil {
		var tagged *publisherError
		if errors.As(err, &tagged) {
			return recordPagesFailure(outputDir, p.Project, p.SiteURL, buildName, event.runID, tagged.reason, err)
		}
		return recordPagesFailure(outputDir, p.Project, p.SiteURL, buildName, event.runID, ReasonOther, withReason(ReasonOther, err))
	}
	branch := staticValueOr(p.Branch, "main")
	timeout := p.uploadTimeout()
	// Wrangler appends to this file by name, so its directory is one that only
	// this user can put files in.
	resultDir, err := os.MkdirTemp("", "wrangler-")
	if err != nil {
		return fmt.Errorf("pages upload output dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(resultDir) }()
	outputPath := filepath.Join(resultDir, "output.ndjson")

	uploadCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	webDir := staticValueOr(p.WebDir, "../web")
	command := p.Command
	if command == "" {
		command = filepath.Join(webDir, "node_modules", ".bin", "wrangler")
	}
	if strings.Contains(command, "/") && !filepath.IsAbs(command) {
		command, err = filepath.Abs(command)
		if err != nil {
			return fmt.Errorf("pages upload wrangler path: %w", err)
		}
	}
	cmd := exec.CommandContext(uploadCtx, command, "pages", "deploy", buildDir, "--project-name", p.Project, "--branch", branch)
	cmd.Dir = webDir
	cmd.Env = pagesUploadEnviron(os.Environ(), map[string]string{
		"CLOUDFLARE_ACCOUNT_ID":     p.AccountID,
		"CLOUDFLARE_API_TOKEN":      p.Token,
		"WRANGLER_OUTPUT_FILE_PATH": outputPath,
		// Wrangler sends the checkout's last commit with a deployment. A git
		// directory that does not exist leaves it nothing to read.
		"GIT_DIR": filepath.Join(resultDir, "no-git"),
		// A cache of this upload's own, without the account that a sign-in in
		// the checkout stored.
		"WRANGLER_CACHE_DIR":    filepath.Join(resultDir, "cache"),
		"WRANGLER_SEND_METRICS": "false",
		"WRANGLER_WRITE_LOGS":   "false",
		"CI":                    "true",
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
	stderr := &limitedBuffer{limit: 64 * 1024}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		// Standard output stays unread: after some errors Wrangler reports
		// the account there, with its email and every account's name and id.
		logPagesUploadOutput(ctx, stderr.redacted(p.Token, p.AccountID), p.Token, p.AccountID)
		if errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
			return recordPagesFailure(outputDir, p.Project, p.SiteURL, buildName, event.runID, ReasonPagesTimedOut,
				withReason(ReasonPagesTimedOut, fmt.Errorf("pages upload timed out after %s: %w", timeout, err)))
		}
		reason := classifyPagesFailure(readWranglerOutput(outputPath))
		return recordPagesFailure(outputDir, p.Project, p.SiteURL, buildName, event.runID, reason,
			withReason(reason, fmt.Errorf("pages upload failed: %w", err)))
	}
	projectURL, deployed := pagesDeployResult(outputPath)
	if !deployed {
		return recordPagesFailure(outputDir, p.Project, p.SiteURL, buildName, event.runID, ReasonPagesFailed,
			withReason(ReasonPagesFailed, errors.New("pages upload finished without a deployment result")))
	}
	if err := writePagesState(outputDir, pagesState{
		Project:    p.Project,
		SiteURL:    p.SiteURL,
		URL:        projectURL,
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

// redacted replaces the secrets and, when the output reached the limit, drops
// an end that is the first part of one of them, which the cut can have left.
func (b *limitedBuffer) redacted(secrets ...string) string {
	out := b.String()
	full := len(out) == b.limit
	for _, secret := range secrets {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "[redacted]")
		}
	}
	if !full {
		return out
	}
	cut := 0
	for _, secret := range secrets {
		for n := len(secret) - 1; n > cut; n-- {
			if strings.HasSuffix(out, secret[:n]) {
				cut = n
			}
		}
	}
	return out[:len(out)-cut]
}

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
	Code         int    `json:"code"`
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

func pagesDeployResult(path string) (projectURL string, deployed bool) {
	for _, entry := range readWranglerOutput(path) {
		if entry.Type == "pages-deploy" && entry.URL != "" {
			return pagesProjectURL(entry.URL), true
		}
	}
	return "", false
}

func pagesProjectURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Host == "" || u.Host != u.Hostname() || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	labels := strings.Split(host, ".")
	if len(labels) < 4 || !strings.HasSuffix(host, ".pages.dev") {
		return ""
	}
	for _, label := range labels {
		if label == "" {
			return ""
		}
	}
	return "https://" + strings.Join(labels[1:], ".")
}

// Wrangler's message names only the failed request, so a refused token shows in
// Cloudflare's error code alone.
var pagesTokenRefusedCodes = map[int]bool{
	1000: true, 6003: true, 9106: true, 9109: true, 10000: true,
}

func classifyPagesFailure(entries []wranglerOutputEntry) string {
	message := ""
	for _, entry := range entries {
		if entry.Type == "command-failed" {
			if pagesTokenRefusedCodes[entry.Code] {
				return ReasonPagesTokenRefused
			}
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

func recordPagesFailure(outputDir, project, siteURL, buildName string, runID int64, reason string, publishErr error) error {
	state, _ := ReadPagesState(outputDir, project)
	var uploadedAt time.Time
	if state.UploadedAt != nil {
		uploadedAt = *state.UploadedAt
	}
	writeErr := writePagesState(outputDir, pagesState{
		Project: project, SiteURL: siteURL, URL: state.URL, UploadedAt: uploadedAt, Failure: reason,
		Build: buildName, RunID: runID,
	})
	if writeErr != nil {
		return errors.Join(publishErr, fmt.Errorf("record pages upload failure: %w", writeErr))
	}
	return publishErr
}

// PagesLeftOnline is the failure the admin shows when the site is no longer
// static but an upload is on record: Sill deletes nothing at Cloudflare.
const PagesLeftOnline = "The site is no longer published as static files. The copy at Cloudflare Pages stays online as last uploaded; remove or replace it at Cloudflare."

// PagesState is the last Cloudflare Pages upload result the admin may show.
type PagesState struct {
	Project    string     `json:"project"`
	URL        string     `json:"url"`
	UploadedAt *time.Time `json:"uploaded_at,omitempty"`
	Failure    string     `json:"failure"`
}

type pagesStateFile struct {
	Project    string     `json:"project"`
	SiteURL    string     `json:"site_url,omitempty"`
	URL        string     `json:"url"`
	UploadedAt *time.Time `json:"uploaded_at,omitempty"`
	Failure    string     `json:"failure"`
	Build      string     `json:"build,omitempty"`
	RunID      int64      `json:"run_id,omitempty"`
}

type pagesState struct {
	Project    string
	SiteURL    string
	URL        string
	UploadedAt time.Time
	Failure    string
	Build      string
	RunID      int64
}

const pagesStateName = "pages-upload.json"

func writePagesState(outputDir string, state pagesState) error {
	var uploadedAt *time.Time
	if !state.UploadedAt.IsZero() {
		uploadedAt = &state.UploadedAt
	}
	body, err := json.Marshal(pagesStateFile{
		Project: state.Project, SiteURL: state.SiteURL, URL: state.URL, UploadedAt: uploadedAt, Failure: state.Failure,
		Build: state.Build, RunID: state.RunID,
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

func readPagesStateFile(outputDir string) (pagesStateFile, error) {
	body, err := os.ReadFile(filepath.Join(outputDir, pagesStateName))
	if errors.Is(err, os.ErrNotExist) {
		return pagesStateFile{}, nil
	}
	if err != nil {
		return pagesStateFile{}, err
	}
	var state pagesStateFile
	if err := json.Unmarshal(body, &state); err != nil {
		return pagesStateFile{}, err
	}
	return state, nil
}

func failedPagesBuildReusable(outputDir, project, siteURL string, runID int64) bool {
	state, err := readPagesStateFile(outputDir)
	if err != nil || state.Project != project || state.SiteURL != siteURL || state.Failure == "" || state.RunID != runID || state.Build == "" {
		return false
	}
	if state.Build != filepath.Base(state.Build) || state.Build == "." || state.Build == ".." {
		return false
	}
	current, err := filepath.EvalSymlinks(filepath.Join(outputDir, "current"))
	if err != nil {
		return false
	}
	build, err := filepath.EvalSymlinks(filepath.Join(outputDir, "builds", state.Build))
	return err == nil && current == build
}

// ReadPagesState returns the last upload result for project, or the zero
// state when none belongs to it.
func ReadPagesState(outputDir, project string) (PagesState, error) {
	state, err := readPagesStateFile(outputDir)
	if err != nil {
		return PagesState{}, err
	}
	if state.Project != project {
		return PagesState{}, nil
	}
	return PagesState{
		Project: state.Project, URL: state.URL, UploadedAt: state.UploadedAt, Failure: state.Failure,
	}, nil
}

package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	removedPageTarget     = "/removed_page"
	removedPageRuleStatus = "302"
	removedPageLifetime   = 8 * 24 * time.Hour
	pagesStaticRuleLimit  = 2000
	redirectLineLimit     = 1000
)

type removedPagesPlan struct {
	uploadDir string
	cleanup   func()
	uploaded  []string
	removed   map[string]time.Time
}

// prepareRemovedPages compares the build with the last successful upload and
// makes the upload copy whose redirect rules send removed addresses to a missing
// page. The build itself is never rewritten.
func prepareRemovedPages(ctx context.Context, outputDir, buildDir, project string, now time.Time) (removedPagesPlan, error) {
	plan := removedPagesPlan{uploadDir: buildDir, cleanup: func() {}}
	uploaded, err := publicBuildAddresses(buildDir)
	if err != nil {
		return plan, fmt.Errorf("list the build's public addresses: %w", err)
	}
	plan.uploaded = uploaded
	plan.removed = removedAddresses(outputDir, project, uploaded, now)

	lines, leftOut, err := removedPageRules(buildDir, plan.removed)
	if err != nil {
		return plan, err
	}
	if leftOut > 0 {
		slog.InfoContext(ctx, "pages removed-address rules left out", "event", "deploy.pages_removed_rules_left_out", "count", leftOut)
	}
	if len(lines) == 0 {
		return plan, nil
	}

	copyDir, err := os.MkdirTemp("", "sill-pages-upload-")
	if err != nil {
		return plan, fmt.Errorf("make pages upload copy: %w", err)
	}
	plan.cleanup = func() { _ = os.RemoveAll(copyDir) }
	plan.uploadDir = filepath.Join(copyDir, "site")
	if err := copyBuildTree(buildDir, plan.uploadDir); err != nil {
		plan.cleanup()
		return plan, fmt.Errorf("copy the build for the pages upload: %w", err)
	}
	if err := addRemovedPageRules(plan.uploadDir, lines); err != nil {
		plan.cleanup()
		return plan, err
	}
	return plan, nil
}

func publicBuildAddresses(buildDir string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	err := filepath.WalkDir(buildDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(buildDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "404.html" || rel == "_headers" || rel == "_redirects" || strings.HasPrefix(rel, "_astro/") {
			return nil
		}
		var address string
		switch {
		case rel == "index.html":
			address = "/"
		case strings.HasSuffix(rel, "/index.html"):
			address = "/" + strings.TrimSuffix(rel, "index.html")
		case strings.HasSuffix(rel, ".html"):
			address = "/" + strings.TrimSuffix(rel, ".html")
		default:
			address = "/" + rel
		}
		if !seen[address] {
			seen[address] = true
			out = append(out, address)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

func removedAddresses(outputDir, project string, uploaded []string, now time.Time) map[string]time.Time {
	removed := map[string]time.Time{}
	state, err := readPagesStateFile(outputDir)
	if err != nil || state.Project != project || state.Uploaded == nil {
		return removed
	}
	for address, at := range state.Removed {
		removed[address] = at
	}
	cutoff := now.Add(-removedPageLifetime)
	current := map[string]bool{}
	for _, address := range uploaded {
		current[address] = true
		delete(removed, address)
	}
	for address, at := range removed {
		if !at.After(cutoff) {
			delete(removed, address)
		}
	}
	for _, address := range state.Uploaded {
		if !current[address] {
			if _, ok := removed[address]; !ok {
				removed[address] = now
			}
		}
	}
	return removed
}

type removedPageRule struct {
	address string
	at      time.Time
	line    string
}

func removedPageRules(buildDir string, removed map[string]time.Time) ([]string, int, error) {
	own, staticRules, err := readUploadRedirectRules(filepath.Join(buildDir, "_redirects"))
	if err != nil {
		return nil, 0, fmt.Errorf("read the build's redirect rules: %w", err)
	}
	room := pagesStaticRuleLimit - staticRules
	if room < 0 {
		room = 0
	}
	rules := make([]removedPageRule, 0, len(removed))
	leftOut := 0
	for address, at := range removed {
		line := address + " " + removedPageTarget + " " + removedPageRuleStatus
		answered := redirectRulesAnswer(own, address)
		if !redirectSourceSafe(address) || utf8.RuneCountInString(line) > redirectLineLimit || answered {
			if !answered {
				leftOut++
			}
			continue
		}
		rules = append(rules, removedPageRule{address: address, at: at, line: line})
	}
	sort.Slice(rules, func(i, j int) bool {
		pi, pj := removedAddressPriority(rules[i].address), removedAddressPriority(rules[j].address)
		if pi != pj {
			return pi < pj
		}
		if !rules[i].at.Equal(rules[j].at) {
			return rules[i].at.After(rules[j].at)
		}
		return rules[i].address < rules[j].address
	})
	if len(rules) > room {
		leftOut += len(rules) - room
		rules = rules[:room]
	}
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		lines = append(lines, rule.line)
	}
	return lines, leftOut, nil
}

func removedAddressPriority(address string) int {
	if strings.HasPrefix(address, "/pagefind/") {
		return 2
	}
	if strings.HasSuffix(address, "/") || address == "/" || !strings.Contains(filepath.Base(address), ".") {
		return 0
	}
	return 1
}

func redirectSourceSafe(address string) bool {
	if !utf8.ValidString(address) {
		return false
	}
	for _, r := range address {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	// Wrangler reads a source as a URL: * and : make a pattern, ? and # cut the
	// path short, and % starts an escape.
	return !strings.ContainsAny(address, "*:?#%")
}

type uploadRedirectRule struct {
	source string
	valid  bool
}

// readUploadRedirectRules returns the site's own rules and how many of them
// Wrangler counts as static: those before the first pattern.
func readUploadRedirectRules(path string) ([]uploadRedirectRule, int, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var rules []uploadRedirectRule
	staticRules, patternSeen := 0, false
	for line := range strings.Lines(string(body)) {
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || len(fields) > 3 || !strings.HasPrefix(fields[0], "/") {
			continue
		}
		valid := validRedirectSourcePattern(fields[0])
		rules = append(rules, uploadRedirectRule{source: fields[0], valid: valid})
		patternSeen = patternSeen || redirectLineHasPattern(line)
		if !patternSeen {
			staticRules++
		}
	}
	return rules, staticRules, nil
}

func redirectRulesAnswer(rules []uploadRedirectRule, address string) bool {
	for _, rule := range rules {
		if rule.valid && redirectSourceMatches(rule.source, address) {
			return true
		}
	}
	return false
}

// redirectLineHasPattern reports whether line is a rule that Wrangler may take
// for a pattern. From the first one on it counts every rule, exact ones too,
// against its limit of 100 pattern rules.
func redirectLineHasPattern(line string) bool {
	fields := strings.Fields(line)
	return len(fields) > 0 && !strings.HasPrefix(fields[0], "#") && strings.ContainsAny(fields[0], "*:")
}

func redirectSourceStatic(source string) bool {
	if strings.Contains(source, "*") {
		return false
	}
	for segment := range strings.SplitSeq(source, "/") {
		if strings.HasPrefix(segment, ":") {
			return false
		}
	}
	return true
}

func validRedirectSourcePattern(source string) bool {
	if strings.HasSuffix(source, "!") {
		return false
	}
	segments := strings.Split(source, "/")
	splat := segments[len(segments)-1] == "*"
	if splat {
		segments = segments[:len(segments)-1]
	}
	names := map[string]bool{}
	for _, segment := range segments {
		if strings.Contains(segment, "*") {
			return false
		}
		if !strings.HasPrefix(segment, ":") {
			continue
		}
		name := strings.TrimPrefix(segment, ":")
		if name == "" || name == "splat" || names[name] || !redirectIdentifier(name) {
			return false
		}
		names[name] = true
	}
	return true
}

func redirectIdentifier(value string) bool {
	for i, r := range value {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return value != ""
}

func redirectSourceMatches(source, address string) bool {
	if redirectSourceStatic(source) {
		return source == address
	}
	segments := strings.Split(source, "/")
	splat := segments[len(segments)-1] == "*"
	if splat {
		segments = segments[:len(segments)-1]
	}
	parts := strings.Split(address, "/")
	if splat {
		if len(parts) <= len(segments) {
			return false
		}
	} else if len(parts) != len(segments) {
		return false
	}
	for i, segment := range segments {
		if strings.HasPrefix(segment, ":") {
			if parts[i] == "" {
				return false
			}
			continue
		}
		if parts[i] != segment {
			return false
		}
	}
	return true
}

// addRemovedPageRules puts lines before the first pattern rule. None of the
// site's own rules answers these addresses, so the order changes no answer.
func addRemovedPageRules(uploadDir string, lines []string) error {
	path := filepath.Join(uploadDir, "_redirects")
	body, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the upload copy's redirect rules: %w", err)
	}
	var before, after strings.Builder
	patternSeen := false
	for line := range strings.Lines(string(body)) {
		patternSeen = patternSeen || redirectLineHasPattern(line)
		if patternSeen {
			after.WriteString(line)
		} else {
			before.WriteString(line)
		}
	}
	text := before.String()
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += strings.Join(lines, "\n") + "\n" + after.String()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return fmt.Errorf("write the upload copy's redirect rules: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write the upload copy's redirect rules: %w", err)
	}
	return nil
}

func copyBuildTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(destination, 0o755)
		}
		target := filepath.Join(destination, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if entry.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if err := os.Link(path, target); err == nil {
			return nil
		}
		return copyBuildFile(path, target, info.Mode().Perm())
	})
}

func copyBuildFile(source, target string, mode os.FileMode) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	return errors.Join(copyErr, closeErr)
}

package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// BuildError is a failed static build. Page is the last page the build
// reached and Reason one line safe to show in the admin; Error keeps the
// build output for the server log.
type BuildError struct {
	Page      string
	Reason    string
	PagesDone int
	err       error
}

func (e *BuildError) Error() string { return e.err.Error() }

func (e *BuildError) Unwrap() error { return e.err }

const maxReasonLen = 200

var (
	ansiCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
	// Astro prints "▶ src/pages/x.astro" before a route file's pages, then
	// "├─ /path/index.html (+3ms)" per page; the timing follows once the page
	// is written, so the last page line can lack it.
	routeFileLine = regexp.MustCompile(`▶\s+(\S+)`)
	pageLine      = regexp.MustCompile(`[├└]─\s+(\S+)(\s+\(\+)?`)
	errorLine     = regexp.MustCompile(`(?i)(\[error\]|\berror\b)`)
	// Leading log decorations: a clock time, bracketed tags, an "error" word.
	logPrefix = regexp.MustCompile(`^(\d{1,2}:\d{2}:\d{2}(\.\d+)?\s+|\[[^\]]*\]\s*|(?i:error)\b:?\s*)+`)
	// Absolute file-system paths and file URLs, POSIX and Windows.
	fsPath = regexp.MustCompile(`(file://)?([A-Za-z]:\\|~/|/)[^\s'"()<>,;]*[/\\][^\s'"()<>,;]*`)
)

// newBuildError reads the page and the reason from the build's output.
// secrets are the environment values the build ran with; none of them, and
// no absolute path, reaches Reason.
func newBuildError(base error, output string, timedOut bool, timeout time.Duration, secrets []string) *BuildError {
	output = ansiCodes.ReplaceAllString(output, "")
	be := &BuildError{err: base}
	for _, line := range strings.Split(output, "\n") {
		if m := routeFileLine.FindStringSubmatch(line); m != nil && be.Page == "" {
			be.Page = m[1]
		}
		if m := pageLine.FindStringSubmatch(line); m != nil {
			be.Page = m[1]
			if m[2] != "" {
				be.PagesDone++
			}
		}
	}
	switch {
	case timedOut:
		be.Reason = fmt.Sprintf("The build timed out after %s.", timeout)
	default:
		be.Reason = firstErrorLine(output)
		if be.Reason == "" {
			be.Reason = "The build command failed."
		}
	}
	be.Reason = scrubReason(be.Reason, secrets)
	return be
}

// firstErrorLine returns the first line that reports an error, without log
// decorations. When that line holds only the marker, the message is on the
// next non-empty line.
func firstErrorLine(output string) string {
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if !errorLine.MatchString(line) {
			continue
		}
		if msg := strings.TrimSpace(logPrefix.ReplaceAllString(strings.TrimSpace(line), "")); msg != "" {
			return msg
		}
		for _, next := range lines[i+1:] {
			if next = strings.TrimSpace(next); next != "" {
				return strings.TrimSpace(logPrefix.ReplaceAllString(next, ""))
			}
		}
	}
	return ""
}

// scrubReason replaces environment values and absolute paths and cuts s to
// one short line.
func scrubReason(s string, secrets []string) string {
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, v := range secrets {
		s = strings.ReplaceAll(s, v, "[redacted]")
	}
	s = fsPath.ReplaceAllString(s, "[path]")
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxReasonLen {
		s = string([]rune(s)[:maxReasonLen-1]) + "…"
	}
	return s
}

// envSecrets returns the values in env worth hiding: every value, and each
// entry of a list such as PATH, of at least six characters. Shorter values
// such as "1" or "en" would hide ordinary words. A value that is a whole
// absolute path is left to the path rule, which also hides what follows it.
func envSecrets(env []string) []string {
	var out []string
	for _, kv := range env {
		_, v, _ := strings.Cut(kv, "=")
		for _, s := range append([]string{v}, strings.Split(v, string(filepath.ListSeparator))...) {
			if len(s) >= 6 && fsPath.FindString(s) != s {
				out = append(out, s)
			}
		}
	}
	return out
}

// failureReason is the one line a failed run shows in the admin. A failure
// other than the static build, such as the deploy hook or a CDN purge, uses
// its first line, scrubbed the same way.
func failureReason(err error) string {
	if be, ok := errors.AsType[*BuildError](err); ok {
		return be.Reason
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	return scrubReason(first, nil)
}

// countPages counts the HTML pages a build wrote.
func countPages(dir string) (int, error) {
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".html") {
			n++
		}
		return nil
	})
	return n, err
}

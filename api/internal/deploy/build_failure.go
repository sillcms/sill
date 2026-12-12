package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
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
	// Any word with a slash: absolute and relative paths, file and web URLs,
	// POSIX and Windows.
	pathLike = regexp.MustCompile(`[^\s'"()<>,;]*[/\\][^\s'"()<>,;]*`)
	// Bare file names, such as "x.astro" or ".env".
	fileName = regexp.MustCompile(`(?i)[\w.@-]*\.(astro|mdx?|[cm]?[jt]sx?|json5?|css|scss|sass|less|html?|ya?ml|toml|env|sh|txt|lock|vue|svelte|log|sql|pem|key|crt|ini|conf|cfg)\b`)
)

// buildProgress follows the pages a build finishes as its output streams,
// before the output is cut down to its tail, so a long build's count is whole.
// The build's stdout and stderr share one buildProgress, which exec then
// writes from one goroutine.
type buildProgress struct {
	partial []byte
	page    string
	done    int
}

// maxProgressLine bounds an unfinished line; a line that long names no page.
const maxProgressLine = 64 << 10

func (p *buildProgress) Write(b []byte) (int, error) {
	p.partial = append(p.partial, b...)
	for {
		i := bytes.IndexByte(p.partial, '\n')
		if i < 0 {
			break
		}
		p.line(string(p.partial[:i]))
		p.partial = p.partial[i+1:]
	}
	if len(p.partial) > maxProgressLine {
		p.partial = append([]byte(nil), p.partial[len(p.partial)-maxProgressLine:]...)
	}
	return len(b), nil
}

// flush reads the last line when the output did not end with a newline.
func (p *buildProgress) flush() {
	if len(p.partial) > 0 {
		p.line(string(p.partial))
		p.partial = nil
	}
}

func (p *buildProgress) line(line string) {
	line = ansiCodes.ReplaceAllString(line, "")
	if m := routeFileLine.FindStringSubmatch(line); m != nil && p.page == "" {
		p.page = m[1]
	}
	if m := pageLine.FindStringSubmatch(line); m != nil {
		p.page = m[1]
		if m[2] != "" {
			p.done++
		}
	}
}

// newBuildError takes the page and the count from progress and the reason
// from the build's output. secrets are the environment values the build ran
// with; none of them, and no file path or file name, reaches Reason.
func newBuildError(base error, output string, progress *buildProgress, timedOut bool, timeout time.Duration, secrets []string) *BuildError {
	progress.flush()
	output = ansiCodes.ReplaceAllString(output, "")
	be := &BuildError{err: base, Page: progress.page, PagesDone: progress.done}
	switch {
	case timedOut:
		be.Reason = fmt.Sprintf("The build timed out after %s.", timeout)
	default:
		be.Reason = scrubReason(firstErrorLine(output), secrets)
		if be.Reason == "" {
			be.Reason = "The build command failed."
		}
	}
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

// scrubReason replaces paths, environment values and file names and cuts s to
// one short line. A value of six characters or more is hidden wherever it
// appears; a shorter one, such as "1" or "en", only as a whole word, so it does
// not cut ordinary words apart.
func scrubReason(s string, secrets []string) string {
	s = pathLike.ReplaceAllString(s, "[path]")
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, v := range secrets {
		if len(v) >= 6 {
			s = strings.ReplaceAll(s, v, "[redacted]")
			continue
		}
		s = replaceWord(s, v, "[redacted]")
	}
	s = fileName.ReplaceAllString(s, "[file]")
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxReasonLen {
		s = string([]rune(s)[:maxReasonLen-1]) + "…"
	}
	return s
}

// replaceWord replaces each occurrence of word in s not inside a longer word
// of letters, digits and underscores.
func replaceWord(s, word, with string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, word)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(word)
		if !wordByteAt(s, i-1) && !wordByteAt(s, end) {
			b.WriteString(s[:i])
			b.WriteString(with)
		} else {
			b.WriteString(s[:end])
		}
		s = s[end:]
	}
}

func wordByteAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// envSecrets returns every value in env, each entry of a list such as PATH,
// and the host and host:port of each URL value, for scrubReason to hide. A
// failed fetch names the host without the URL around it.
func envSecrets(env []string) []string {
	var out []string
	for _, kv := range env {
		_, v, _ := strings.Cut(kv, "=")
		for _, s := range append([]string{v}, strings.Split(v, string(filepath.ListSeparator))...) {
			if s = strings.TrimSpace(s); s == "" {
				continue
			}
			out = append(out, s)
			if u, err := url.Parse(s); err == nil && u.Host != "" {
				out = append(out, u.Host, u.Hostname())
			}
		}
	}
	return out
}

// stepError is a publisher's failure with the fixed sentence the admin shows
// for it. Error keeps the publisher's own error for the server log.
type stepError struct {
	reason string
	err    error
}

func (e *stepError) Error() string { return e.err.Error() }

func (e *stepError) Unwrap() error { return e.err }

// stepFailure wraps a publisher's error with the sentence for its step.
func stepFailure(p Publisher, err error) error {
	reason := "A publish step failed; the server log has the details."
	switch p.(type) {
	case *WebhookPublisher:
		reason = "The deploy hook failed; the server log has the details."
	case *StaticPublisher:
		reason = "The static build could not run; the server log has the details."
	}
	return &stepError{reason: reason, err: err}
}

// failureReason is the one line a failed run shows in the admin. A failed
// static build gives its scrubbed reason; any other failure a fixed sentence,
// never the error's own text.
func failureReason(err error) string {
	if be, ok := errors.AsType[*BuildError](err); ok {
		return be.Reason
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The run timed out."
	}
	if se, ok := errors.AsType[*stepError](err); ok {
		return se.reason
	}
	return "The run failed; the server log has the details."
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

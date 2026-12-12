package deploy

import (
	"bytes"
	"unicode"
	"unicode/utf8"
)

// buildProgress counts the pages an Astro build writes while its output
// streams, so a build longer than the kept output tail still counts whole.
// Astro logs "15:04:05   ├─ /path/index.html" without a newline when it starts
// a page and " (+3ms)" once the page is written. Output written while the page
// renders, such as a warning, lands after the path and ends the line early;
// the completion then arrives on a later line of its own. A build that fails
// mid-page leaves the page unfinished. The build's stdout and stderr share one
// writer, which exec calls from one goroutine.
type buildProgress struct {
	line     []byte
	overflow bool
	done     int
	// open is set while a started page has no completion yet.
	open bool
	// started is the open page's path, or "" when it was not certain.
	started string
}

// maxProgressLine bounds the line kept while it streams; a longer line holds
// no page path short enough to keep.
const maxProgressLine = 8 << 10

var (
	pageMarkers = [][]byte{[]byte("├─ "), []byte("└─ ")}
	notWritten  = []byte("file not created")
	// Astro ends a page line with its render time, or with "(cached)" or
	// "(restored)" when an incremental build skipped the page.
	pageFinished = [][]byte{[]byte("(+"), []byte("(cached)"), []byte("(restored)")}
	htmlSuffix   = []byte(".html")
)

func (p *buildProgress) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		chunk := b
		if i >= 0 {
			chunk = b[:i]
		}
		if !p.overflow {
			if len(p.line)+len(chunk) > maxProgressLine {
				p.overflow = true
				p.line = p.line[:0]
			} else {
				p.line = append(p.line, chunk...)
			}
		}
		if i < 0 {
			break
		}
		p.endLine()
		b = b[i+1:]
	}
	return n, nil
}

// finish reads a last line the output did not end with a newline, such as
// the page line of a build that failed on that page.
func (p *buildProgress) finish() {
	p.endLine()
}

func (p *buildProgress) endLine() {
	if p.overflow {
		// The line is lost, so the open page's path is no longer certain.
		p.started = ""
	} else {
		p.parse(p.line)
	}
	p.line = p.line[:0]
	p.overflow = false
}

func (p *buildProgress) parse(line []byte) {
	prefix, rest, ok := splitPageLine(line)
	if !ok {
		// A line of its own that completes the open page, after output the
		// page wrote while rendering.
		if p.open && isPageFinished(bytes.TrimSpace(line)) {
			p.complete(line)
		}
		return
	}
	path, tail := rest, []byte(nil)
	if i := bytes.IndexByte(rest, ' '); i >= 0 {
		path, tail = rest[:i], bytes.TrimSpace(rest[i+1:])
	}
	if isPageFinished(tail) {
		p.complete(tail)
		return
	}
	p.open = true
	p.started = ""
	if isLogClock(prefix) {
		p.started = pagePath(path)
	}
}

func (p *buildProgress) complete(tail []byte) {
	p.open, p.started = false, ""
	if !bytes.Contains(tail, notWritten) {
		p.done++
	}
}

func isPageFinished(b []byte) bool {
	for _, f := range pageFinished {
		if bytes.HasPrefix(b, f) {
			return true
		}
	}
	return false
}

// splitPageLine splits a page line at its tree marker into what comes before
// the marker and the rest of the line.
func splitPageLine(line []byte) (prefix, rest []byte, ok bool) {
	for _, marker := range pageMarkers {
		if i := bytes.Index(line, marker); i >= 0 {
			return line[:i], line[i+len(marker):], true
		}
	}
	return nil, nil, false
}

// isLogClock reports whether prefix is the timestamp Astro's logger puts
// before a page line, in any locale's digits and separators. Other output
// with a tree marker, such as a file listing, has no such prefix, so its
// paths are never taken for the failed page.
func isLogClock(prefix []byte) bool {
	digits := 0
	for _, r := range string(prefix) {
		switch {
		case unicode.IsDigit(r):
			digits++
		case r == ' ' || r == '.' || r == ':' || r == ' ' || r == ' ':
		default:
			return false
		}
	}
	return digits > 0
}

// pagePath returns the page path in path, Astro's output file name for the
// page, or "" when it is not certain. The path ends in ".html"; output the
// page wrote while rendering, or the error of a page that failed, is written
// straight after it, as in "/broken/index.html15:04:05 [ERROR] ...". That
// rest is dropped when it is a clock in any locale's digits and separators,
// and anything else makes the path uncertain.
func pagePath(path []byte) string {
	i := bytes.LastIndex(path, htmlSuffix)
	if i < 0 {
		return ""
	}
	end := i + len(htmlSuffix)
	if rest := path[end:]; len(rest) > 0 && !isClock(rest) {
		return ""
	}
	return safePagePath(string(path[:end]))
}

// isClock reports whether b is a time of day such as "15:04:05", "15.04.05"
// or the same in another script's digits.
func isClock(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	digits := 0
	for _, r := range string(b) {
		switch {
		case unicode.IsDigit(r):
			digits++
		case r == ':' || r == '.':
		default:
			return false
		}
	}
	return digits >= 4 && digits <= 6
}

// failedPage returns the page the build stopped on, when it is certain and
// safe to show.
func (p *buildProgress) failedPage() string {
	if !p.open {
		return ""
	}
	return p.started
}

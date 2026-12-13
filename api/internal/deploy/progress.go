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
	// routes is set once Astro has announced its static routes; a page line
	// printed before that, such as a listing from another build step, is not
	// Astro's.
	routes bool
}

// maxProgressLine bounds the line kept while it streams; a longer line holds
// no page path short enough to keep.
const maxProgressLine = 8 << 10

var (
	pageMarkers = [][]byte{[]byte("├─ "), []byte("└─ ")}
	notWritten  = []byte("(file not created, response body was empty)")
	// Astro ends a page line with its render time, or with "(cached)" or
	// "(restored)" when an incremental build skipped the page.
	pageSkipped = [][]byte{[]byte("(cached)"), []byte("(restored)")}
	htmlSuffix  = []byte(".html")
	// Astro's logger writes its clock, a space, then the page line's two-space
	// indent before the tree marker.
	clockGap = []byte("   ")
	// Astro announces its pages with one of these banners.
	routeBanners = [][]byte{[]byte("generating static routes"), []byte("prerendering static routes")}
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
	if isRouteBanner(bytes.TrimSpace(line)) {
		p.routes = true
		return
	}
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
	if p.routes && isLogClock(prefix) {
		p.started = pagePath(path)
	}
}

func (p *buildProgress) complete(tail []byte) {
	p.open, p.started = false, ""
	if !bytes.HasSuffix(tail, notWritten) {
		p.done++
	}
}

func isRouteBanner(b []byte) bool {
	for _, banner := range routeBanners {
		if bytes.Equal(b, banner) {
			return true
		}
	}
	return false
}

// isPageFinished reports whether b, trimmed, is all of Astro's completion of a
// page: "(cached)", "(restored)", or the render time such as "(+12ms)",
// "(+1.23s)" or "(+1m 5s)", optionally followed by the note that the file was
// not created. Render output that only starts like one does not close the page.
func isPageFinished(b []byte) bool {
	for _, skipped := range pageSkipped {
		if bytes.Equal(b, skipped) {
			return true
		}
	}
	rest, ok := bytes.CutPrefix(b, []byte("(+"))
	if !ok {
		return false
	}
	stat, rest, ok := bytes.Cut(rest, []byte(")"))
	if !ok || !isRenderTime(stat) {
		return false
	}
	if len(rest) == 0 {
		return true
	}
	note, ok := bytes.CutPrefix(rest, []byte(" "))
	return ok && bytes.Equal(note, notWritten)
}

// isRenderTime reports whether b is a render time as Astro prints it: "12ms",
// "1.23s" or "1m 5s".
func isRenderTime(b []byte) bool {
	if n, ok := bytes.CutSuffix(b, []byte("ms")); ok {
		return isDigits(n)
	}
	if mins, secs, ok := bytes.Cut(b, []byte("m ")); ok {
		secs, ok = bytes.CutSuffix(secs, []byte("s"))
		return ok && isDigits(mins) && isDigits(secs)
	}
	secs, ok := bytes.CutSuffix(b, []byte("s"))
	if !ok {
		return false
	}
	whole, frac, ok := bytes.Cut(secs, []byte("."))
	return ok && isDigits(whole) && len(frac) == 2 && isDigits(frac)
}

func isDigits(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(b) > 0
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

// isLogClock reports whether prefix is exactly what Astro's logger puts
// before a page line: a full clock in any locale's digits and separators, and
// the three spaces after it. Other output with a tree marker, such as a
// numbered file listing, has no such prefix, so its paths are never taken for
// the failed page.
func isLogClock(prefix []byte) bool {
	clock, ok := bytes.CutSuffix(prefix, clockGap)
	return ok && isClock(clock)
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

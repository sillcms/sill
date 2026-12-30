package deploy

import "bytes"

// buildProgress counts the pages an Astro build writes while its output
// streams, so a build longer than the kept output tail still counts whole.
// Astro logs "15:04:05   ├─ /path/index.html" without a newline when it starts
// a page and " (+3ms)" once the page is written. Output written while the page
// renders, such as a warning, lands after the path and ends the line early;
// the completion then arrives on a later line of its own. The page a
// failed build stopped on comes from the build report instead, because a page
// can print a line shaped like Astro's. The build's stdout and stderr share
// one writer, which exec calls from one goroutine.
type buildProgress struct {
	line     []byte
	overflow bool
	done     int
	onDone   func(int)
	// open is set while a started page has no completion yet.
	open bool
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
	if !p.overflow {
		p.parse(p.line)
	}
	p.line = p.line[:0]
	p.overflow = false
}

func (p *buildProgress) parse(line []byte) {
	rest, ok := cutPageLine(line)
	if !ok {
		// A line of its own that completes the open page, after output the
		// page wrote while rendering.
		if p.open && isPageFinished(bytes.TrimSpace(line)) {
			p.complete(line)
		}
		return
	}
	_, tail, _ := bytes.Cut(rest, []byte(" "))
	if tail = bytes.TrimSpace(tail); isPageFinished(tail) {
		p.complete(tail)
		return
	}
	p.open = true
}

func (p *buildProgress) complete(tail []byte) {
	p.open = false
	if !bytes.HasSuffix(tail, notWritten) {
		p.done++
		if p.onDone != nil {
			p.onDone(p.done)
		}
	}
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

// cutPageLine returns what follows the tree marker of a page line.
func cutPageLine(line []byte) (rest []byte, ok bool) {
	for _, marker := range pageMarkers {
		if _, rest, ok := bytes.Cut(line, marker); ok {
			return rest, true
		}
	}
	return nil, false
}

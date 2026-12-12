package deploy

import (
	"bytes"
)

// buildProgress counts the pages an Astro build writes while its output
// streams, so a build longer than the kept output tail still counts whole.
// Astro prints "├─ /path/index.html" when it starts a page and the rest of
// that line, such as " (+3ms)", once the page is written; a build that fails
// mid-page leaves the line unfinished. The build's stdout and stderr share one
// writer, which exec calls from one goroutine.
type buildProgress struct {
	line     []byte
	overflow bool
	done     int
	// started is the page whose line has no completion yet.
	started string
}

// maxProgressLine bounds the line kept while it streams; a longer line holds
// no page path short enough to keep.
const maxProgressLine = 8 << 10

var (
	pageMarkers  = [][]byte{[]byte("├─ "), []byte("└─ ")}
	notWritten   = []byte("file not created")
	pageFinished = []byte("(")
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
	rest := pageLineRest(line)
	if rest == nil {
		return
	}
	path, tail := rest, []byte(nil)
	if i := bytes.IndexByte(rest, ' '); i >= 0 {
		path, tail = rest[:i], bytes.TrimSpace(rest[i+1:])
	}
	if !bytes.HasPrefix(tail, pageFinished) {
		p.started = string(trimLogTime(path))
		return
	}
	p.started = ""
	if !bytes.Contains(tail, notWritten) {
		p.done++
	}
}

func pageLineRest(line []byte) []byte {
	for _, marker := range pageMarkers {
		if i := bytes.Index(line, marker); i >= 0 {
			return line[i+len(marker):]
		}
	}
	return nil
}

// trimLogTime drops the "15:04:05" that starts Astro's next log line when a
// page fails: the page line has no newline, so its error is written straight
// after the path, as in "/broken/index.html15:04:05 [ERROR] ...".
func trimLogTime(path []byte) []byte {
	const clock = len("15:04:05")
	n := len(path)
	if n <= clock {
		return path
	}
	t := path[n-clock:]
	for i, c := range t {
		if i == 2 || i == 5 {
			if c != ':' {
				return path
			}
		} else if c < '0' || c > '9' {
			return path
		}
	}
	return path[:n-clock]
}

// failedPage returns the page the build stopped on, when it is safe to show.
func (p *buildProgress) failedPage() string {
	return safePagePath(p.started)
}

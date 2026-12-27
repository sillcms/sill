package redirects

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Match kinds a redirect source can have. A pattern source has a final /*
// (captured as :splat) or :name segments; anything else matches one path.
const (
	MatchExact   = "exact"
	MatchPattern = "pattern"
)

// maxHops bounds how far Follow walks a redirect chain.
const maxHops = 20

type sourcePattern struct {
	source   string
	segments []string
	splat    bool
	params   []string
	// literalLen is the length of the source before its first parameter or *,
	// the main precedence key between patterns.
	literalLen int
}

// parseSource splits a source path into literal and :name segments. It reports
// false for syntax the front door cannot match: a * anywhere but a final /*,
// a parameter name that is not a letter or _ followed by letters, digits or _,
// the reserved name splat, and a name used twice. The pattern holds the source
// as encodePath writes it, so a path passed to match has to be written that way.
func parseSource(source string) (sourcePattern, bool) {
	source = encodePath(source)
	p := sourcePattern{source: source, literalLen: len(source)}
	segments := strings.Split(source, "/")
	if segments[len(segments)-1] == "*" {
		p.splat = true
		segments = segments[:len(segments)-1]
		p.literalLen = len(source) - 1
	}
	offset := 0
	for _, seg := range segments {
		if strings.Contains(seg, "*") {
			return sourcePattern{}, false
		}
		if name, ok := strings.CutPrefix(seg, ":"); ok {
			if !isIdent(name) || name == "splat" || containsString(p.params, name) {
				return sourcePattern{}, false
			}
			p.params = append(p.params, name)
			p.literalLen = min(p.literalLen, offset)
		}
		offset += len(seg) + 1
	}
	p.segments = segments
	if p.splat {
		p.params = append(p.params, "splat")
	}
	return p, true
}

func (p sourcePattern) isPattern() bool { return len(p.params) > 0 }

// match returns the captured parameter values when path matches the pattern.
// A parameter matches one non-empty segment; the splat matches the rest of the
// path after the final slash, which may be empty.
func (p sourcePattern) match(path string) (map[string]string, bool) {
	if !strings.HasPrefix(path, p.source[:p.literalLen]) {
		return nil, false
	}
	parts := strings.Split(path, "/")
	if p.splat && len(parts) <= len(p.segments) || !p.splat && len(parts) != len(p.segments) {
		return nil, false
	}
	params := map[string]string{}
	for i, seg := range p.segments {
		if name, ok := strings.CutPrefix(seg, ":"); ok {
			if parts[i] == "" {
				return nil, false
			}
			params[name] = parts[i]
			continue
		}
		if parts[i] != seg {
			return nil, false
		}
	}
	if p.splat {
		params["splat"] = strings.Join(parts[len(p.segments):], "/")
	}
	return params, true
}

// sourceMatchKind reports MatchPattern for a source with a final /* or a
// :name segment. The generated redirects.match_kind column applies the same
// rule in SQL.
func sourceMatchKind(source string) string {
	if strings.HasSuffix(source, "/*") || strings.Contains(source, "/:") {
		return MatchPattern
	}
	return MatchExact
}

func sourceParams(source string) []string {
	p, ok := parseSource(source)
	if !ok || p.params == nil {
		return []string{}
	}
	return p.params
}

// expandTarget replaces each :name token whose name is in params. The result is
// validated when anything was replaced, because the request path supplied it.
func expandTarget(target string, params map[string]string) (string, bool) {
	var b strings.Builder
	replaced := false
	for i := 0; i < len(target); {
		name := identAt(target, i+1)
		if target[i] != ':' || name == "" {
			b.WriteByte(target[i])
			i++
			continue
		}
		value, ok := params[name]
		if !ok {
			b.WriteString(target[i : i+1+len(name)])
		} else {
			b.WriteString(value)
			replaced = true
		}
		i += 1 + len(name)
	}
	if !replaced {
		return target, true
	}
	expanded := b.String()
	return expanded, ValidTarget(expanded)
}

// tokensOutsidePath reports whether target uses one of names outside its path,
// where a request-supplied value could change the host, query or fragment.
func tokensOutsidePath(target string, names []string) bool {
	start, end, ok := targetPathBounds(target)
	for i := 0; i < len(target); i++ {
		name := identAt(target, i+1)
		if target[i] != ':' || name == "" || !containsString(names, name) {
			continue
		}
		if !ok || i < start || i >= end {
			return true
		}
	}
	return false
}

func targetPathBounds(target string) (int, int, bool) {
	start := 0
	if !strings.HasPrefix(target, "/") {
		schemeEnd := strings.Index(target, "://")
		if schemeEnd < 0 {
			return 0, 0, false
		}
		slash := strings.IndexByte(target[schemeEnd+3:], '/')
		if slash < 0 {
			return 0, 0, false
		}
		start = schemeEnd + 3 + slash
	}
	end := len(target)
	if i := strings.IndexAny(target[start:], "?#"); i >= 0 {
		end = start + i
	}
	return start, end, true
}

func identAt(s string, i int) string {
	j := i
	for j < len(s) && (s[j] == '_' || isLetter(s[j]) || j > i && s[j] >= '0' && s[j] <= '9') {
		j++
	}
	return s[i:j]
}

func isIdent(s string) bool { return s != "" && identAt(s, 0) == s }

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Table matches request paths against a snapshot of redirect rules: an exact
// source wins, then the pattern with the longest literal text before its first
// parameter or *, then a pattern without * over one with it, then the source
// that sorts first.
type Table struct {
	exact    map[string]Redirect
	patterns *patternNode
}

type tableRule struct {
	pattern  sourcePattern
	redirect Redirect
}

// before reports whether r wins over o for a path both match. Of two sources
// that spell one path, the one written as browsers send it wins.
func (r *tableRule) before(o *tableRule) bool {
	a, b := r.pattern, o.pattern
	if a.literalLen != b.literalLen {
		return a.literalLen > b.literalLen
	}
	if a.splat != b.splat {
		return b.splat
	}
	if a.source != b.source {
		return a.source < b.source
	}
	return r.redirect.SourcePath == a.source && o.redirect.SourcePath != b.source
}

// first returns the one of two rules that wins. Either can be nil.
func first(a, b *tableRule) *tableRule {
	if a == nil || b != nil && b.before(a) {
		return b
	}
	return a
}

// patternNode holds the pattern rules that start with the same segments, so a
// lookup visits only the rules that can match, however many there are.
type patternNode struct {
	literal map[string]*patternNode
	param   *patternNode
	// rule ends at this node, and splat goes on with a final /*.
	rule, splat *tableRule
}

func (n *patternNode) add(r *tableRule) {
	for _, seg := range r.pattern.segments {
		next := n.literal[seg]
		if strings.HasPrefix(seg, ":") {
			next = n.param
		}
		if next == nil {
			next = &patternNode{literal: map[string]*patternNode{}}
			if strings.HasPrefix(seg, ":") {
				n.param = next
			} else {
				n.literal[seg] = next
			}
		}
		n = next
	}
	if r.pattern.splat {
		n.splat = first(n.splat, r)
	} else {
		n.rule = first(n.rule, r)
	}
}

// find returns the rule that wins for the segments of a path, or else best.
func (n *patternNode) find(segments []string, best *tableRule) *tableRule {
	if n == nil {
		return best
	}
	if len(segments) == 0 {
		return first(best, n.rule)
	}
	best = n.literal[segments[0]].find(segments[1:], first(best, n.splat))
	if segments[0] != "" {
		best = n.param.find(segments[1:], best)
	}
	return best
}

// NewTable builds a lookup table. Rules whose source does not parse are left out.
func NewTable(list []Redirect) *Table {
	t := &Table{exact: make(map[string]Redirect, len(list))}
	for _, r := range list {
		p, ok := parseSource(r.SourcePath)
		switch {
		case !ok:
		case p.isPattern():
			if t.patterns == nil {
				t.patterns = &patternNode{literal: map[string]*patternNode{}}
			}
			t.patterns.add(&tableRule{pattern: p, redirect: r})
		default:
			// Two stored sources can spell one path, such as one in Hebrew letters and
			// one with their escapes. An editor's rule wins over an import's, then the
			// source written as browsers send it.
			old, taken := t.exact[p.source]
			if !taken || old.OnlyWhenMissing && !r.OnlyWhenMissing ||
				old.OnlyWhenMissing == r.OnlyWhenMissing && r.SourcePath == p.source {
				t.exact[p.source] = r
			}
		}
	}
	return t
}

// Lookup returns the rule that wins for path and its target with parameters
// filled in. It reports false when no rule matches, when the winning pattern's
// expanded target is not a valid target, and when a Location redirect would
// send path to itself.
//
// An exact rule marked OnlyWhenMissing is an import's fallback, so an editor
// pattern that matches path wins over it, whichever was created first.
//
// A source and path match when they differ only in how characters are encoded,
// so a source in Hebrew letters matches the escapes a browser sends.
func (t *Table) Lookup(path string) (Redirect, string, bool) {
	path = encodePath(path)
	r, ok := t.exact[path]
	target := r.Target
	if t.patterns != nil && (!ok || r.OnlyWhenMissing) {
		if rule := t.patterns.find(strings.Split(path, "/"), nil); rule != nil {
			params, _ := rule.pattern.match(path)
			expanded, valid := expandTarget(rule.redirect.Target, params)
			if !valid {
				return Redirect{}, "", false
			}
			r, target, ok = rule.redirect, expanded, true
		}
	}
	if !ok || sendsLocation(r.Status) && TargetMatchesPath(target, path) {
		return Redirect{}, "", false
	}
	return r, target, true
}

// lookupPaths returns the two paths the front door looks up the rules with for
// a request to path: the path as Fiber reads it, then its page.
func lookupPaths(path string) [2]string {
	read := resolveDotSegments(encodePath(path))
	return [2]string{read, pageOf(read)}
}

// lookupRequest is Lookup for a visitor's request to path.
func (t *Table) lookupRequest(path string) (Redirect, string, bool) {
	return t.lookupAny(lookupPaths(path))
}

func (t *Table) lookupAny(paths [2]string) (Redirect, string, bool) {
	if EscapedTwice(paths[1]) {
		return Redirect{}, "", false
	}
	r, target, ok := t.Lookup(paths[0])
	if !ok && paths[1] != paths[0] {
		r, target, ok = t.Lookup(paths[1])
	}
	return r, target, ok
}

// Hop is one redirect followed from Path. Slash marks the site's own
// redirect, to the clean path or to add a trailing slash; its Rule is empty.
type Hop struct {
	Path   string   `json:"path"`
	Rule   Redirect `json:"rule"`
	Target string   `json:"target"`
	Slash  bool     `json:"slash,omitempty"`
}

// PagePath returns the one spelling of path, which is still percent-encoded and
// starts with a slash, that the front door files a page under. Paths share it
// only when the renderer reads them as the same address: an escaped letter,
// digit, "-", ".", "_" or "~" stands for itself, other escapes have capital
// digits, a byte that a URL path cannot hold is escaped, "." and ".." segments
// are resolved, and escaped tabs and line breaks are left out.
//
// Fiber resolves dot segments before the front door sees a path, so PagePath
// does that first too: a path has the same page as it was sent and as Fiber
// reads it. Leaving out a tab can uncover another dot segment, which is resolved
// as well.
//
// An escaped reserved character keeps its escape, so "/what%3F/" and "/a%2Cb/"
// are pages of their own. Extra slashes stay, for CleanPath, and so does a "%"
// that starts no escape. A path EscapedTwice reports has no page at all.
func PagePath(path string) string { return pageOf(resolveDotSegments(encodePath(path))) }

// pageOf is PagePath for a path as Fiber reads it.
func pageOf(page string) string {
	if !strings.Contains(page, "%0") {
		return page
	}
	// The renderer decodes no part of a path with a malformed escape, or one that
	// is not UTF-8.
	if text, err := url.PathUnescape(page); err != nil || !utf8.ValidString(text) {
		return page
	}
	return resolveDotSegments(escapedBreaks.Replace(page))
}

// escapedBreaks removes what a browser-style URL parser, the renderer's
// included, drops from a path. Every "%" of a well-formed path starts an escape,
// so no replacement can join two others.
var escapedBreaks = strings.NewReplacer("%09", "", "%0A", "", "%0D", "")

// resolveDotSegments resolves "." and ".." segments as Fiber does, which leaves
// one slash, not two, of "//.".
func resolveDotSegments(path string) string {
	if !strings.Contains(path, "/.") {
		return path
	}
	segments := strings.Split(path[1:], "/")
	kept := segments[:0]
	for i, seg := range segments {
		switch seg {
		case ".":
		case "..":
			kept = kept[:max(len(kept)-1, 0)]
		default:
			kept = append(kept, seg)
			continue
		}
		if i == len(segments)-1 && (len(kept) == 0 || kept[len(kept)-1] != "") {
			kept = append(kept, "")
		}
	}
	return "/" + strings.Join(kept, "/")
}

// EscapedTwice reports whether page, a path PagePath returned, holds an escaped
// "%" followed by two hex digits, as "/%2561bout/" does. The renderer decodes a
// path until it stops changing, so it reads such a path as another address. The
// front door answers it 404. The site has no page there: slugs, language
// prefixes, URL patterns and media keys cannot hold a "%".
func EscapedTwice(page string) bool {
	for {
		_, after, found := strings.Cut(page, "%25")
		if !found {
			return false
		}
		if _, ok := escapeAt("%"+after, 0); ok {
			return true
		}
		page = after
	}
}

// encodePath writes each character of path one way, as PagePath describes,
// without changing which characters it has. "?" and "#" stay, because in a
// redirect source they end the path. A "%" that starts no escape stays, unless
// the digits after it come from escapes: it is then written "%25", as Fiber does,
// so that it does not start an escape nobody sent. A path with a space or a
// control character is returned as it is, and ValidTarget refuses it.
func encodePath(path string) string {
	odd := false
	for i := 0; i < len(path); i++ {
		if path[i] <= ' ' || path[i] == 0x7f {
			return path
		}
		if path[i] != '%' {
			odd = odd || !inPath(path[i])
			continue
		}
		if value, ok := escapeAt(path, i); ok {
			odd = odd || unreserved(value) || path[i+1] >= 'a' || path[i+2] >= 'a'
			i += 2
		}
	}
	if !odd {
		return path
	}
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); i++ {
		c, escaped := path[i], false
		if c == '%' {
			if c, escaped = escapeAt(path, i); !escaped {
				// A zero byte, which path cannot have, marks it.
				b.WriteByte(0)
				continue
			}
			i += 2
		}
		if unreserved(c) || !escaped && inPath(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&15])
		}
	}
	encoded := b.String()
	if !strings.Contains(encoded, "\x00") {
		return encoded
	}
	return strings.ReplaceAll(madeEscape.ReplaceAllString(encoded, "%25$1"), "\x00", "%")
}

// madeEscape finds a "%" without an escape, marked by encodePath, in front of
// two hex digits.
var madeEscape = regexp.MustCompile(`\x00([0-9A-Fa-f]{2})`)

// escapeAt returns the byte that the two hex digits after path[i], a "%", stand
// for, and false when there are none.
func escapeAt(path string, i int) (byte, bool) {
	if i+2 >= len(path) {
		return 0, false
	}
	value, err := strconv.ParseUint(path[i+1:i+3], 16, 8)
	return byte(value), err == nil
}

// unreserved reports the characters that mean the same escaped or not (RFC 3986
// section 2.3).
func unreserved(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0
}

// inPath reports the printable characters a URL path holds without an escape.
func inPath(c byte) bool {
	return c < 0x7f && strings.IndexByte("\"<>\\^`{|}", c) < 0
}

// CleanPath writes every run of slashes in path, which is still percent-encoded,
// as one slash. A backslash, and an encoded slash or backslash, count as slashes
// because the renderer reads them so. Every other escape stays as it is.
func CleanPath(path string) string {
	odd := false
	for i := 0; i < len(path) && !odd; i++ {
		n := slashLen(path[i:])
		odd = n > 0 && (path[i] != '/' || slashLen(path[i+n:]) > 0)
	}
	if !odd {
		return path
	}
	var b strings.Builder
	b.Grow(len(path))
	for i := 0; i < len(path); {
		n := slashLen(path[i:])
		if n == 0 {
			b.WriteByte(path[i])
			i++
			continue
		}
		b.WriteByte('/')
		for ; n > 0; n = slashLen(path[i:]) {
			i += n
		}
	}
	return b.String()
}

// slashLen returns the length of the slash s starts with, or 0.
func slashLen(s string) int {
	switch {
	case s == "":
		return 0
	case s[0] == '/', s[0] == '\\':
		return 1
	case s[0] == '%' && len(s) >= 3:
		switch s[1:3] {
		case "2F", "2f", "5C", "5c":
			return 3
		}
	}
	return 0
}

// slashRedirect returns the address the site redirects path to when no rule
// matches it: the front door cleans its slashes, then the renderer
// (trailingSlash "always") and static mode add a trailing slash to a path whose
// last segment is not a file name.
func slashRedirect(path string) (string, bool) {
	if EscapedTwice(path) {
		return "", false
	}
	if clean := CleanPath(path); clean != path {
		return clean, true
	}
	last := path[strings.LastIndexByte(path, '/')+1:]
	if last == "" || strings.Contains(last, ".") {
		return "", false
	}
	return path + "/", true
}

// Follow walks the redirects a visitor to path would follow, including the
// site's trailing-slash redirect. It stops at a path nothing redirects, a
// target outside the site, a status without a Location, or a path seen
// before, which it reports as a loop. A chain longer than maxHops also counts
// as a loop. It follows a rule marked OnlyWhenMissing as if no page existed.
func (t *Table) Follow(path string) ([]Hop, bool) {
	return t.follow(path, func(string) bool { return false })
}

// follow is Follow, except that a rule marked OnlyWhenMissing does not apply at
// a path hasPage reports.
func (t *Table) follow(path string, hasPage func(path string) bool) ([]Hop, bool) {
	hops := []Hop{}
	seen := map[string]bool{}
	visit := func(path string) (again bool) {
		sent := lookupPaths(path)[0]
		again = seen[sent]
		seen[sent] = true
		return again
	}
	visit(path)
	for len(hops) < maxHops {
		r, target, ok := t.lookupRequest(path)
		if !ok || r.OnlyWhenMissing && hasPage(path) {
			next, slash := slashRedirect(PagePath(path))
			if !slash {
				return hops, false
			}
			hops = append(hops, Hop{Path: path, Target: next, Slash: true})
			if visit(next) {
				return hops, true
			}
			path = next
			continue
		}
		hops = append(hops, Hop{Path: path, Rule: r, Target: target})
		next, local := localTargetPath(target)
		if !local || !sendsLocation(r.Status) {
			return hops, false
		}
		if visit(next) {
			return hops, true
		}
		path = next
	}
	return hops, true
}

package redirects

import "strings"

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
// the reserved name splat, and a name used twice.
func parseSource(source string) (sourcePattern, bool) {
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

// before reports whether p wins over o for a path both match.
func (p sourcePattern) before(o sourcePattern) bool {
	if p.literalLen != o.literalLen {
		return p.literalLen > o.literalLen
	}
	if p.splat != o.splat {
		return o.splat
	}
	return p.source < o.source
}

// first returns the one of two rules that wins. Either can be nil.
func first(a, b *tableRule) *tableRule {
	if a == nil || b != nil && b.pattern.before(a.pattern) {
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
			t.exact[r.SourcePath] = r
		}
	}
	return t
}

// HasPatterns reports whether the table has a pattern rule.
func (t *Table) HasPatterns() bool { return t.patterns != nil }

// Lookup returns the rule that wins for path and its target with parameters
// filled in. It reports false when no rule matches, when the winning pattern's
// expanded target is not a valid target, and when a Location redirect would
// send path to itself.
//
// An exact rule marked OnlyWhenMissing is an import's fallback, so an editor
// pattern that matches path wins over it, whichever was created first.
func (t *Table) Lookup(path string) (Redirect, string, bool) {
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

// Hop is one redirect followed from Path. Slash marks the site's own
// redirect, to the clean path or to add a trailing slash; its Rule is empty.
type Hop struct {
	Path   string   `json:"path"`
	Rule   Redirect `json:"rule"`
	Target string   `json:"target"`
	Slash  bool     `json:"slash,omitempty"`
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
	seen := map[string]bool{path: true}
	for len(hops) < maxHops {
		r, target, ok := t.Lookup(path)
		if !ok || r.OnlyWhenMissing && hasPage(path) {
			next, slash := slashRedirect(path)
			if !slash {
				return hops, false
			}
			hops = append(hops, Hop{Path: path, Target: next, Slash: true})
			if seen[next] {
				return hops, true
			}
			seen[next] = true
			path = next
			continue
		}
		hops = append(hops, Hop{Path: path, Rule: r, Target: target})
		next, local := localTargetPath(target)
		if !local || !sendsLocation(r.Status) {
			return hops, false
		}
		if seen[next] {
			return hops, true
		}
		seen[next] = true
		path = next
	}
	return hops, true
}

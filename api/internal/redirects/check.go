package redirects

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/model"
	slugs "gocms/api/internal/slug"
)

// TestResult is what a visitor to Path gets from the redirect table.
type TestResult struct {
	Path string `json:"path"`
	// Rule is the rule that wins for Path, or nil when none matches. One marked
	// OnlyWhenMissing applies only while Path has no page; see SourceEntry.
	Rule *Redirect `json:"rule"`
	// SourceEntry is the entry whose public URL is Path, set only when Rule is
	// marked OnlyWhenMissing. While it is published a visitor gets its page
	// instead of the redirect, so Chain does not follow Rule.
	SourceEntry *TargetEntry `json:"source_entry"`
	// Target is Rule's target with the path's parameters filled in.
	Target string `json:"target,omitempty"`
	// Chain lists every redirect followed from Path.
	Chain []Hop `json:"chain"`
	Loop  bool  `json:"loop"`
	// Destination is the site path the chain ends on, or empty when it ends
	// outside the site, on a 410 or 451, or in a loop.
	Destination string `json:"destination"`
	// TargetEntry is the entry whose public URL is Destination, if any.
	TargetEntry *TargetEntry `json:"target_entry"`
}

// TargetEntry identifies the entry a redirect ends on.
type TargetEntry struct {
	ID        uuid.UUID `json:"id"`
	Type      string    `json:"type"`
	Lang      string    `json:"lang"`
	Slug      string    `json:"slug"`
	Status    string    `json:"status"`
	Published bool      `json:"published"`
}

// TestInput asks what a visitor to Path would get. Rule, when set, is tested as
// if saved: it replaces the redirect RuleID names, or is added when RuleID is nil.
type TestInput struct {
	Path   string     `json:"path"`
	Rule   *Input     `json:"rule"`
	RuleID *uuid.UUID `json:"rule_id"`
}

// Test reports the winning rule, the redirect chain and the entry it ends on
// for one path. It returns a ValidationError for a path that is not a site
// path or an invalid rule.
func (s *Store) Test(ctx context.Context, in TestInput) (TestResult, error) {
	if !validSitePath(in.Path) {
		return TestResult{}, ValidationError{Msg: "path must be a site path starting with /", Field: "path"}
	}
	if in.Rule != nil {
		if err := in.Rule.validate(); err != nil {
			var v ValidationError
			if errors.As(err, &v) {
				v.Field = "rule." + v.Field
			}
			return TestResult{}, v
		}
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (TestResult, error) {
		list, err := listAll(ctx, tx)
		if err != nil {
			return TestResult{}, err
		}
		if in.Rule != nil {
			candidate := Redirect{SourcePath: in.Rule.SourcePath, Target: in.Rule.Target, Status: in.Rule.Status,
				MatchKind: sourceMatchKind(in.Rule.SourcePath), Params: sourceParams(in.Rule.SourcePath)}
			if in.RuleID != nil {
				candidate.ID = *in.RuleID
			}
			list = withRule(list, candidate)
		}
		return test(ctx, tx, NewTable(list), in.Path)
	})
}

func test(ctx context.Context, q pgx.Tx, t *Table, path string) (TestResult, error) {
	res := TestResult{Path: path}
	if rule, target, ok := t.lookupRequest(path); ok {
		res.Rule, res.Target = &rule, target
	}
	var lookupErr error
	res.Chain, res.Loop = t.follow(path, func(at string) bool {
		entry, err := entryAtPath(ctx, q, at)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			return false
		}
		if at == path {
			res.SourceEntry = entry
		}
		return entry != nil && entry.Published
	})
	if lookupErr != nil {
		return TestResult{}, lookupErr
	}
	switch {
	case res.Loop:
		return res, nil
	case len(res.Chain) == 0:
		res.Destination = path
	default:
		last := res.Chain[len(res.Chain)-1]
		if !last.Slash && !sendsLocation(last.Rule.Status) {
			return res, nil
		}
		dest, local := localTargetPath(last.Target)
		if !local {
			return res, nil
		}
		res.Destination = dest
	}
	entry, err := entryAtPath(ctx, q, res.Destination)
	res.TargetEntry = entry
	return res, err
}

// checkRule tests a saved rule: its source for an exact rule, or a path the
// pattern matches with each parameter set to its own name.
func checkRule(ctx context.Context, q pgx.Tx, t *Table, r Redirect) (TestResult, error) {
	return test(ctx, q, t, samplePath(r.SourcePath))
}

// checkLoop returns a ValidationError when saving in, under id, would make a
// visitor loop through it. A pattern matches paths no sample can cover, so the
// chain is followed from the rule's own sample path and from every other
// rule's source and local target: any concrete path the new rule can be
// reached from through an existing rule is among them.
func checkLoop(list []Redirect, id uuid.UUID, in Input) error {
	if !sendsLocation(in.Status) {
		return nil
	}
	rules := withRule(list, Redirect{ID: id, SourcePath: in.SourcePath, Target: in.Target, Status: in.Status})
	t := NewTable(rules)
	starts := map[string]bool{}
	for _, r := range rules {
		starts[samplePath(r.SourcePath)] = true
		if target, local := localTargetPath(r.Target); local {
			starts[target] = true
		}
	}
	for start := range starts {
		hops, loop := t.Follow(start)
		if !loop {
			continue
		}
		for _, hop := range hops {
			if !hop.Slash && hop.Rule.SourcePath == in.SourcePath {
				return ValidationError{Msg: "target leads back to source_path through other redirects", Field: "target"}
			}
		}
	}
	return nil
}

func samplePath(source string) string {
	p, ok := parseSource(source)
	if !ok || !p.isPattern() {
		return source
	}
	segments := make([]string, len(p.segments))
	for i, seg := range p.segments {
		segments[i] = strings.TrimPrefix(seg, ":")
	}
	if p.splat {
		segments = append(segments, "splat")
	}
	return strings.Join(segments, "/")
}

// withRule returns list with r in place of the rules with r's ID or source.
func withRule(list []Redirect, r Redirect) []Redirect {
	out := make([]Redirect, 0, len(list)+1)
	for _, existing := range list {
		if r.ID != uuid.Nil && existing.ID == r.ID || sameSource(existing.SourcePath, r.SourcePath) {
			continue
		}
		out = append(out, existing)
	}
	return append(out, r)
}

// entryAtPath finds the entry, in any status, whose public URL is path.
func entryAtPath(ctx context.Context, q pgx.Tx, path string) (*TargetEntry, error) {
	langs, err := ActiveLanguages(ctx, q)
	if err != nil {
		return nil, err
	}
	ref, ok := EntryRefAtPath(PagePath(path), langs)
	if !ok {
		return nil, nil
	}
	e := TargetEntry{Type: ref.Type, Lang: ref.Lang, Slug: ref.Slug}
	err = q.QueryRow(ctx, `SELECT id, status FROM entries WHERE type = $1 AND lang = $2 AND slug = $3`,
		ref.Type, ref.Lang, ref.Slug).Scan(&e.ID, &e.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.Published = e.Status == "published"
	return &e, nil
}

// EntryRefAtPath is the inverse of EntryPath; the boolean is false for a path
// no declared type's entry can have. A path without its trailing
// slash still names the entry, because the site adds the slash with a redirect.
func EntryRefAtPath(path string, langs []Language) (EntryRef, bool) {
	return EntryRefAtPathForModel(path, langs, declaredPathModel())
}

// EntryRefAtPathForModel is EntryRefAtPath for a model a test or store was given.
func EntryRefAtPathForModel(path string, langs []Language, m *model.Model) (EntryRef, bool) {
	if !strings.HasSuffix(path, "/") {
		path += "/"
	}
	var lang, home string
	for _, l := range langs {
		h := EntryPath(EntryRef{Type: "page", Slug: "home", Lang: l.Code}, langs)
		if strings.HasPrefix(path, h) && len(h) > len(home) {
			lang, home = l.Code, h
		}
	}
	if lang == "" {
		return EntryRef{}, false
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(path, home), "/")
	if rest == "" {
		return EntryRef{Type: "page", Slug: "home", Lang: lang}, true
	}
	for _, t := range m.Manifest().Types {
		if t.URLPattern == "" {
			continue
		}
		base := strings.TrimPrefix(strings.TrimSuffix(t.URLPattern, "/{slug}"), "/")
		var slug string
		switch {
		case base == "":
			slug = rest
		case strings.HasPrefix(rest, base+"/"):
			slug = strings.TrimPrefix(rest, base+"/")
		default:
			continue
		}
		if slug == "" || strings.Contains(slug, "/") {
			continue
		}
		// The path is percent-encoded, the store holds the canonical decoded
		// spelling; a slug that is no valid canonical slug names no entry.
		decoded, err := url.PathUnescape(slug)
		if err != nil {
			continue
		}
		canonical, err := slugs.Canonical(decoded)
		if err != nil {
			continue
		}
		ref := EntryRef{Type: t.Key, Slug: canonical, Lang: lang}
		if PagePath(EntryPathForModel(ref, langs, m)) == PagePath(path) && !EntryPathReservedForModel(ref, langs, m) {
			return ref, true
		}
	}
	return EntryRef{}, false
}

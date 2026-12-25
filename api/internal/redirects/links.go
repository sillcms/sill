package redirects

import (
	"context"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RulesFor returns a table that answers Once for paths: the exact rules for
// them, with and without the trailing slash, and every pattern. Its rules carry
// only what matching and following one needs.
func RulesFor(ctx context.Context, q Querier, paths []string) (*Table, error) {
	sources := make([]string, 0, 2*len(paths))
	for _, p := range paths {
		sources = append(sources, p)
		if slashed, ok := slashRedirect(p); ok {
			sources = append(sources, slashed)
		}
	}
	rows, err := q.Query(ctx, `SELECT source_path, target, status, only_when_missing FROM redirects
		WHERE match_kind = 'pattern' OR source_path = ANY($1)`, sources)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Redirect, error) {
		var r Redirect
		err := row.Scan(&r.SourcePath, &r.Target, &r.Status, &r.OnlyWhenMissing)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	return NewTable(list), nil
}

// Once returns the rule that applies to a visitor who follows a link to path,
// and its target with parameters filled in. The site's own redirect to the
// trailing slash does not count as a rule. It reports false when no rule
// applies.
func (t *Table) Once(path string) (Redirect, string, bool) {
	if r, target, ok := t.Lookup(path); ok {
		return r, target, true
	}
	if slashed, ok := slashRedirect(path); ok {
		return t.Lookup(slashed)
	}
	return Redirect{}, "", false
}

// SendsLocation reports whether the rule sends visitors to its target, rather
// than answering that the page is gone.
func (r Redirect) SendsLocation() bool { return sendsLocation(r.Status) }

// SourcesTo returns what can lead to an address through one rule: the source of
// every exact rule whose target has one of the entry_link_key values in keys,
// and a regular expression for the sources of each pattern.
func SourcesTo(ctx context.Context, q Querier, keys []string) (exact, patterns []string, err error) {
	rows, err := q.Query(ctx, `SELECT source_path, match_kind = 'pattern' FROM redirects
		WHERE match_kind = 'pattern' OR entry_link_key(target) = ANY($1)`, keys)
	if err != nil {
		return nil, nil, err
	}
	var source string
	var pattern bool
	_, err = pgx.ForEachRow(rows, []any{&source, &pattern}, func() error {
		if !pattern {
			exact = append(exact, source)
		} else if p, ok := parseSource(source); ok {
			patterns = append(patterns, p.regexp())
		}
		return nil
	})
	return exact, patterns, err
}

// regexp matches every path the pattern does, with or without a trailing slash,
// in the syntax Go and PostgreSQL share.
func (p sourcePattern) regexp() string {
	segments := make([]string, len(p.segments))
	for i, seg := range p.segments {
		if strings.HasPrefix(seg, ":") {
			segments[i] = `[^/]+`
		} else {
			segments[i] = regexp.QuoteMeta(seg)
		}
	}
	out := strings.TrimSuffix(strings.Join(segments, "/"), "/")
	if p.splat {
		return out + `(/.*)?`
	}
	return out + `/?`
}

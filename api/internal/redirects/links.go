package redirects

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RulesFor returns a table that answers Once for paths: the exact rules for
// them, with and without the trailing slash, and every pattern. Its rules carry
// only what matching and following one needs.
func RulesFor(ctx context.Context, q Querier, paths []string) (*Table, error) {
	var sources []string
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

// SourcesTo returns the source of every exact rule whose target has one of the
// entry_link_key values in keys.
func SourcesTo(ctx context.Context, q Querier, keys []string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT source_path FROM redirects
		WHERE match_kind <> 'pattern' AND entry_link_key(target) = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

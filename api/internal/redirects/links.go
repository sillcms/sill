package redirects

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Rules returns a table of every rule. The rules carry only what matching and
// following one needs.
func Rules(ctx context.Context, q Querier) (*Table, error) {
	return ReadRules(q.Query(ctx, RulesSQL))
}

// RulesSQL is the query Rules runs, and ReadRules reads its rows, for a caller
// that runs it under a time limit.
const RulesSQL = `SELECT source_path, target, status, only_when_missing FROM redirects`

// ReadRules returns the table of the redirects in rows.
func ReadRules(rows pgx.Rows, err error) (*Table, error) {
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
// and its target with parameters filled in. The site's own redirects, to the
// clean path and to the trailing slash, do not count as a rule. It reports false
// when no rule applies.
func (t *Table) Once(path string) (Redirect, string, bool) {
	for range maxHops {
		paths := lookupPaths(path)
		if r, target, ok := t.lookupAny(paths); ok {
			return r, target, true
		}
		next, ok := slashRedirect(paths[1])
		if !ok {
			break
		}
		path = next
	}
	return Redirect{}, "", false
}

// SendsLocation reports whether the rule sends visitors to its target, rather
// than answering that the page is gone.
func (r Redirect) SendsLocation() bool { return sendsLocation(r.Status) }

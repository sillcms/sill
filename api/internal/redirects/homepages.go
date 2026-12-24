package redirects

import (
	"context"

	"github.com/jackc/pgx/v5"

	"gocms/api/internal/model"
)

// HomeRedirect is a redirect that wins over the homepage the settings choose
// for a language.
type HomeRedirect struct {
	Lang       string `json:"lang"`
	SourcePath string `json:"source_path"`
}

// LockHomepagesTx waits for the entry writes that hold LockAddressesTx and
// blocks new ones until tx ends. A save of the chosen homepages takes it first:
// without it, a page published or moved off the language root at the same time
// would not see the choice, nor the save the page.
func LockHomepagesTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE languages IN ROW EXCLUSIVE MODE`)
	return err
}

// DropHomeRedirectsTx removes the redirects that entry and term moves wrote at
// the root of a language, and at the root's Markdown copy, where the settings
// choose a published homepage: they would win over it. It leaves redirects a
// person made or changed, and reports whether it removed one.
func DropHomeRedirectsTx(ctx context.Context, tx pgx.Tx, m *model.Model) (bool, error) {
	langs, err := homepageLanguages(ctx, tx, `e.status = 'published' AND e.type = ANY($1)`, m.PageTypeKeys())
	if err != nil || len(langs) == 0 {
		return false, err
	}
	paths := []string{}
	for _, l := range langs {
		home := homePath(l.Code, langs)
		paths = append(paths, home, MarkdownMirrorPath(home))
	}
	tag, err := tx.Exec(ctx, `DELETE FROM redirects
		WHERE source_path = ANY($1) AND (entry_id IS NOT NULL OR term_id IS NOT NULL)`, paths)
	return tag.RowsAffected() > 0, err
}

// HomeRedirectsTx lists the redirects a person manages that win at the root of
// a language with a chosen homepage, also while that homepage is not published
// yet. It leaves out those DropHomeRedirectsTx removes once it is.
func HomeRedirectsTx(ctx context.Context, tx pgx.Tx) ([]HomeRedirect, error) {
	langs, err := homepageLanguages(ctx, tx, `true`)
	if err != nil {
		return nil, err
	}
	homes := make([]string, len(langs))
	for i, l := range langs {
		homes[i] = homePath(l.Code, langs)
	}
	rows, err := tx.Query(ctx, `SELECT source_path, target, status FROM redirects
		WHERE (source_path = ANY($1) OR match_kind = 'pattern')
			AND entry_id IS NULL AND term_id IS NULL AND NOT only_when_missing`, homes)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Redirect, error) {
		var r Redirect
		err := row.Scan(&r.SourcePath, &r.Target, &r.Status)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	table := NewTable(list)
	out := []HomeRedirect{}
	for i, l := range langs {
		if rule, _, ok := table.Lookup(homes[i]); ok {
			out = append(out, HomeRedirect{Lang: l.Code, SourcePath: rule.SourcePath})
		}
	}
	return out, nil
}

// homepageLanguages returns the active languages whose homepage, chosen in the
// settings, is an entry e that matches the condition where.
func homepageLanguages(ctx context.Context, tx pgx.Tx, where string, args ...any) ([]Language, error) {
	rows, err := tx.Query(ctx, `SELECT l.code, l.url_prefix, l.is_default FROM languages l
		JOIN site_language_settings s ON s.lang = l.code
		JOIN entries e ON e.id = s.home_entry_id
		WHERE l.active AND `+where+` ORDER BY l.code`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Language, error) {
		var l Language
		err := row.Scan(&l.Code, &l.URLPrefix, &l.IsDefault)
		return l, err
	})
}

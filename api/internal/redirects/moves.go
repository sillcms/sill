package redirects

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// exactRule is a stored rule for one address. owner is the entry or term whose
// move wrote it, or nil when a person or an import did.
type exactRule struct {
	id     uuid.UUID
	source string
	owner  *uuid.UUID
}

// addressRules holds the stored rules a move looks at.
type addressRules struct {
	// exact has the exact rules by the address they match, so a rule is found
	// however its source is spelled.
	exact    map[string][]exactRule
	patterns *Table
}

func (rules addressRules) at(address string) []exactRule {
	return rules.exact[encodePath(address)]
}

// covers reports whether a pattern wins at address when no exact rule does.
func (rules addressRules) covers(address string) bool {
	_, _, covered := rules.patterns.Lookup(address)
	return covered
}

// LockTx blocks other redirect writers until tx ends. A transaction takes it
// before its first change to a redirect and after its row locks on entries and
// terms: two that take them in another order can wait for each other.
func LockTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE redirects IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

// lockAddressRulesTx reads the rules after LockTx: the unique index on
// source_path does not stop a rule in another spelling that is saved at the same
// moment, and nothing stops a pattern.
func lockAddressRulesTx(ctx context.Context, tx pgx.Tx) (addressRules, error) {
	if err := LockTx(ctx, tx); err != nil {
		return addressRules{}, err
	}
	rows, err := tx.Query(ctx, `SELECT id, source_path, coalesce(entry_id, term_id) FROM redirects WHERE match_kind = $1`, MatchExact)
	if err != nil {
		return addressRules{}, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (exactRule, error) {
		var r exactRule
		err := row.Scan(&r.id, &r.source, &r.owner)
		return r, err
	})
	if err != nil {
		return addressRules{}, err
	}
	rules := addressRules{exact: map[string][]exactRule{}}
	for _, r := range list {
		address := encodePath(r.source)
		rules.exact[address] = append(rules.exact[address], r)
	}
	rules.patterns, err = patternTableTx(ctx, tx)
	return rules, err
}

// notOwned reports whether owner's moves did not write every rule in held.
func notOwned(held []exactRule, owner uuid.UUID) bool {
	return slices.ContainsFunc(held, func(r exactRule) bool { return r.owner == nil || *r.owner != owner })
}

func ruleIDs(held []exactRule) []uuid.UUID {
	ids := make([]uuid.UUID, len(held))
	for i, r := range held {
		ids[i] = r.id
	}
	return ids
}

// freeAddressTx removes the exact rules at `to`, the address owner is about to
// have. It returns a ValidationError when a pattern covers `to`, because removing
// the pattern would change every other address it covers, and without
// manageRedirects also when someone else wrote one of the exact rules.
func freeAddressTx(ctx context.Context, tx pgx.Tx, rules addressRules, owner uuid.UUID, to string, manageRedirects bool) error {
	// The front door serves a matching pattern before the page.
	if rules.covers(to) {
		return ValidationError{Msg: "a redirect pattern covers this address; change the pattern first", Field: "slug"}
	}
	held := rules.at(to)
	if len(held) == 0 {
		return nil
	}
	if !manageRedirects && notOwned(held, owner) {
		return ValidationError{Msg: "a managed redirect uses this address; ask an editor to remove it first", Field: "slug"}
	}
	delete(rules.exact, encodePath(to))
	_, err := tx.Exec(ctx, `DELETE FROM redirects WHERE id = ANY($1)`, ruleIDs(held))
	return err
}

// redirectAddressTx records a permanent redirect for m. A rule that someone other
// than m's entry or term wrote at the old address, or a pattern covering it with
// no exact rule there, was what visitors got at that address: it stays in charge,
// and redirectAddressTx reports false.
func redirectAddressTx(ctx context.Context, tx pgx.Tx, rules addressRules, m addressMove) (bool, error) {
	owner := m.entryID
	if owner == nil {
		owner = m.termID
	}
	held := rules.at(m.from)
	if notOwned(held, *owner) || len(held) == 0 && rules.covers(m.from) {
		return false, nil
	}
	if len(held) > 0 {
		_, err := tx.Exec(ctx, `UPDATE redirects SET target = $2, status = 301, updated_at = now() WHERE id = ANY($1)`, ruleIDs(held), m.to)
		return err == nil, err
	}
	id, err := db.NewID()
	if err != nil {
		return false, err
	}
	rules.exact[encodePath(m.from)] = []exactRule{{id: id, source: m.from, owner: owner}}
	_, err = tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, entry_id, term_id)
		VALUES ($1, $2, $3, 301, $4, $5)`, id, m.from, m.to, m.entryID, m.termID)
	return err == nil, err
}

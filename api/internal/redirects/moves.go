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

// exactRules holds the exact rules by the address they match, so a rule is found
// however its source is spelled.
type exactRules map[string][]exactRule

func (rules exactRules) at(address string) []exactRule {
	address = encodePath(address)
	return rules[address]
}

// lockExactRulesTx reads the exact rules after blocking other writers until tx
// ends: the unique index on source_path does not stop a rule in another spelling
// that is saved at the same moment.
func lockExactRulesTx(ctx context.Context, tx pgx.Tx) (exactRules, error) {
	if _, err := tx.Exec(ctx, `LOCK TABLE redirects IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id, source_path, coalesce(entry_id, term_id) FROM redirects WHERE match_kind = $1`, MatchExact)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (exactRule, error) {
		var r exactRule
		err := row.Scan(&r.id, &r.source, &r.owner)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	rules := exactRules{}
	for _, r := range list {
		address := encodePath(r.source)
		rules[address] = append(rules[address], r)
	}
	return rules, nil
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

// freeAddressTx removes held, the rules at the address owner is about to have.
// Without manageRedirects it returns a ValidationError when someone else wrote
// one of them.
func freeAddressTx(ctx context.Context, tx pgx.Tx, held []exactRule, owner uuid.UUID, manageRedirects bool) error {
	if len(held) == 0 {
		return nil
	}
	if !manageRedirects && notOwned(held, owner) {
		return ValidationError{Msg: "a managed redirect uses this address; ask an editor to remove it first", Field: "slug"}
	}
	_, err := tx.Exec(ctx, `DELETE FROM redirects WHERE id = ANY($1)`, ruleIDs(held))
	return err
}

// redirectAddressTx records a permanent redirect for m, whose old address has the
// rules held. It leaves them alone and reports false when someone other than m's
// entry or term wrote one of them.
func redirectAddressTx(ctx context.Context, tx pgx.Tx, held []exactRule, m addressMove) (bool, error) {
	owner := m.entryID
	if owner == nil {
		owner = m.termID
	}
	if notOwned(held, *owner) {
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
	_, err = tx.Exec(ctx, `INSERT INTO redirects (id, source_path, target, status, entry_id, term_id)
		VALUES ($1, $2, $3, 301, $4, $5)`, id, m.from, m.to, m.entryID, m.termID)
	return err == nil, err
}

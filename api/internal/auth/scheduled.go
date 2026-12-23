package auth

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ActiveUserTx loads the user a schedule runs as, with the rights they have
// now, or nil when id is nil or the user is gone or deactivated.
func ActiveUserTx(ctx context.Context, tx pgx.Tx, id *uuid.UUID) (*User, error) {
	if id == nil {
		return nil, nil
	}
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1 AND deactivated_at IS NULL`, *id))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// UnscheduleEntriesTx puts scheduled entries back to draft, for a schedule
// whose user may no longer publish them. The caller holds the entries locked.
func UnscheduleEntriesTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE entries SET status = 'draft', version = version + 1, updated_at = now()
		WHERE id = ANY($1) AND status = 'scheduled'`, ids)
	return err
}

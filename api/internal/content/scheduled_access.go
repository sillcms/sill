package content

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// goesLiveLaterSQL reports whether the entries row aliased e goes live later
// without another decision: the entry is scheduled, its working draft is, or a
// scheduled release holds it.
const goesLiveLaterSQL = `(e.status = 'scheduled'
	OR EXISTS (SELECT 1 FROM entry_drafts sd WHERE sd.entry_id = e.id AND sd.publish_at IS NOT NULL)
	OR EXISTS (SELECT 1 FROM release_entries sr WHERE sr.entry_id = e.id AND sr.release_status = 'scheduled'))`

// CheckSaveTx is ErrForbidden unless u may change what the entry publishes, by
// auth.CanSaveEntry. A nil u is an internal caller. Callers hold the entry row
// locked, so a schedule made meanwhile is either seen here or waits.
func CheckSaveTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User) error {
	return checkScheduledTx(ctx, tx, entryID, u, auth.CanSaveEntry)
}

// checkDeleteTx is ErrForbidden unless u may delete the entry, by
// auth.CanDeleteEntry and, while it goes live later, the right to publish it:
// deleting it takes it out of what someone scheduled. A nil u is an internal
// caller. Callers hold the entry row locked.
func checkDeleteTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User) error {
	return checkScheduledTx(ctx, tx, entryID, u, func(u *auth.User, authorID *uuid.UUID, status string, scheduled bool) bool {
		return auth.CanDeleteEntry(u, authorID, status) && (!scheduled || auth.CanPublishEntry(u, authorID))
	})
}

func checkScheduledTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User,
	allowed func(u *auth.User, authorID *uuid.UUID, status string, scheduled bool) bool) error {
	if u == nil {
		return nil
	}
	var authorID *uuid.UUID
	var status string
	var scheduled bool
	if err := tx.QueryRow(ctx, `SELECT e.author_id, e.status, `+goesLiveLaterSQL+` FROM entries e WHERE e.id = $1`, entryID).
		Scan(&authorID, &status, &scheduled); err != nil {
		return err
	}
	if !allowed(u, authorID, status, scheduled) {
		return ErrForbidden
	}
	return nil
}

// ErrAddressReserved reports a type, language and slug, or a language of a
// translation group, that another entry's scheduled change or release needs.
var ErrAddressReserved = db.Conflict("a scheduled change or release of another entry needs this address; choose another slug")

// reservedAddressesSQL lists the addresses that working drafts and release pins
// take when they go live. An entry scheduled itself holds its address already.
const reservedAddressesSQL = `(SELECT d.entry_id, d.type, d.lang, d.slug, e.translation_group
		FROM entry_drafts d JOIN entries e ON e.id = d.entry_id WHERE d.publish_at IS NOT NULL
	UNION ALL
	SELECT m.entry_id, coalesce(d.type, e.type), coalesce(d.lang, e.lang), m.slug, e.translation_group
		FROM release_entries m JOIN entries e ON e.id = m.entry_id LEFT JOIN entry_drafts d ON d.entry_id = e.id
		WHERE m.release_status = 'scheduled')`

// checkAddressFreeTx is ErrAddressReserved when scheduled work of an entry
// other than id takes in's address, or its language in group.
func checkAddressFreeTx(ctx context.Context, tx pgx.Tx, id, group uuid.UUID, in Input) error {
	var reserved bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+reservedAddressesSQL+` r WHERE r.entry_id <> $1
		AND ((r.type = $2 AND r.lang = $3 AND r.slug = $4) OR (r.translation_group = $5 AND r.lang = $3)))`,
		id, in.Type, in.Lang, in.Slug, group).Scan(&reserved); err != nil {
		return err
	}
	if reserved {
		return ErrAddressReserved
	}
	return nil
}

// movesTo reports whether in gives e another address.
func movesTo(e Entry, in Input) bool {
	return e.Type != in.Type || e.Lang != in.Lang || e.Slug != in.Slug
}

// keepScheduleTx carries the approval, the scheduled working draft and the
// release pin of each entry over a write that just raised its version without
// touching what it publishes. Callers hold the entry rows locked.
func keepScheduleTx(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) error {
	_, err := tx.Exec(ctx, `WITH e AS (SELECT id, version FROM entries WHERE id = ANY($1)),
		reviews AS (UPDATE entry_reviews r SET approved_version = e.version FROM e
			WHERE r.entry_id = e.id AND r.approved_version = e.version - 1),
		drafts AS (UPDATE entry_drafts d SET scheduled_version = e.version FROM e
			WHERE d.entry_id = e.id AND d.scheduled_version = e.version - 1)
		UPDATE release_entries m SET pinned_version = e.version FROM e
			WHERE m.entry_id = e.id AND m.pinned_version = e.version - 1 AND m.release_status <> 'published'`, ids)
	return err
}

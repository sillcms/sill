package content

import (
	"context"
	"errors"
	"fmt"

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
const reservedAddressesSQL = `(SELECT d.entry_id, d.type, d.lang, d.slug, e.translation_group, e.title, e.author_id, false AS release
		FROM entry_drafts d JOIN entries e ON e.id = d.entry_id WHERE d.publish_at IS NOT NULL
	UNION ALL
	SELECT m.entry_id, m.type, m.lang, m.slug, e.translation_group, e.title, e.author_id, true
		FROM release_entries m JOIN entries e ON e.id = m.entry_id
		WHERE m.release_status = 'scheduled')`

// lockAddressesSQL locks, until the transaction ends, the address and the
// language in the translation group of each row of addresses(type, lang, slug,
// translation_group), which the statement defines. Whoever takes or reserves an
// address locks it, in key order and after any entry, and only then checks in a
// new statement that it is free. An author chooses the slug, so the keys are the
// two-number kind (see db.LockTextTx).
const lockAddressesSQL = `SELECT pg_advisory_xact_lock(kind, key) FROM (
	SELECT hashtext('entry_address') AS kind, hashtext(type || '/' || lang || '/' || slug) AS key FROM addresses
	UNION SELECT hashtext('entry_language'), hashtext(translation_group::text || '/' || lang) FROM addresses
	ORDER BY kind, key) k`

// ReserveAddressesTx locks the addresses that the scheduled drafts and release
// pins of entries ids take when they go live. It is ErrConflict when another
// entry has one that its entry moves to, and ErrAddressReserved when other
// scheduled work does. Call it after the write that schedules them, with the
// entries locked.
func ReserveAddressesTx(ctx context.Context, tx pgx.Tx, ids ...uuid.UUID) error {
	if _, err := tx.Exec(ctx, `WITH addresses AS (SELECT * FROM `+reservedAddressesSQL+` r WHERE r.entry_id = ANY($1)) `+lockAddressesSQL, ids); err != nil {
		return err
	}
	var taken, reserved bool
	if err := tx.QueryRow(ctx, `WITH reserved AS `+reservedAddressesSQL+`,
		moving AS (SELECT r.* FROM reserved r JOIN entries e ON e.id = r.entry_id
			WHERE r.entry_id = ANY($1) AND (r.type, r.lang, r.slug) <> (e.type, e.lang, e.slug))
		SELECT EXISTS (SELECT 1 FROM moving m JOIN entries o ON o.id <> m.entry_id AND o.lang = m.lang
				AND (o.type = m.type AND o.slug = m.slug OR o.translation_group = m.translation_group)),
			EXISTS (SELECT 1 FROM moving m JOIN reserved o ON o.entry_id <> m.entry_id AND o.lang = m.lang
				AND (o.type = m.type AND o.slug = m.slug OR o.translation_group = m.translation_group))`,
		ids).Scan(&taken, &reserved); err != nil {
		return err
	}
	switch {
	case taken:
		return ErrConflict
	case reserved:
		return ErrAddressReserved
	}
	return nil
}

// checkAddressFreeTx locks in's address, and its language in group, for entry
// id to take. It is ErrAddressReserved when scheduled work of another entry
// takes either, naming that entry when u may read it.
func checkAddressFreeTx(ctx context.Context, tx pgx.Tx, id, group uuid.UUID, in Input, u *auth.User) error {
	if _, err := tx.Exec(ctx, `WITH addresses AS (SELECT $1::text AS type, $2::text AS lang, $3::text AS slug, $4::uuid AS translation_group) `+
		lockAddressesSQL, in.Type, in.Lang, in.Slug, group); err != nil {
		return err
	}
	reservation, err := addressReservationTx(ctx, tx, id, group, in)
	if err != nil {
		return err
	}
	if reservation != nil {
		return reservation.err(u)
	}
	return nil
}

// addressReservation is the scheduled work that holds an address.
type addressReservation struct {
	title    string
	authorID *uuid.UUID
	release  bool
}

func (r addressReservation) holder() string {
	if r.release {
		return fmt.Sprintf("a scheduled release pin for %q", r.title)
	}
	return fmt.Sprintf("a scheduled change to %q", r.title)
}

func (r addressReservation) err(u *auth.User) error {
	if u == nil || !u.Has(auth.CapEntriesRead) || !auth.CanAccessEntry(u, r.authorID) {
		return ErrAddressReserved
	}
	return reservedAddressError{holder: r.holder()}
}

// reservedAddressError names the entry whose scheduled work holds an address
// for a caller allowed to read that entry.
type reservedAddressError struct {
	holder string
}

func (e reservedAddressError) Error() string {
	return e.holder + " needs this address; choose another slug"
}

func (e reservedAddressError) Unwrap() error { return ErrAddressReserved }

// addressReservedReason is what a release says about an entry whose address other
// scheduled work holds. A release stores it for everyone who may read the entry,
// so it never names the holder.
const addressReservedReason = "needs an address that a scheduled change or release of another entry takes"

// addressReservationTx returns the scheduled work of an entry other than id
// that takes in's address, or its language in group. The caller holds both
// locked. nil means none does.
func addressReservationTx(ctx context.Context, tx pgx.Tx, id, group uuid.UUID, in Input) (*addressReservation, error) {
	var reservation addressReservation
	err := tx.QueryRow(ctx, `SELECT r.title, r.author_id, r.release FROM `+reservedAddressesSQL+` r WHERE r.entry_id <> $1
		AND ((r.type = $2 AND r.lang = $3 AND r.slug = $4) OR (r.translation_group = $5 AND r.lang = $3)) LIMIT 1`,
		id, in.Type, in.Lang, in.Slug, group).Scan(&reservation.title, &reservation.authorID, &reservation.release)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &reservation, nil
}

// lockPinAddressesTx locks the addresses pins take that their entries, in
// before, do not have.
func lockPinAddressesTx(ctx context.Context, tx pgx.Tx, pins []PinnedEntry, before []Entry) error {
	var types, langs, slugs []string
	var groups []uuid.UUID
	for i, pin := range pins {
		if in := pin.input(); movesTo(before[i], in) {
			types, langs, slugs = append(types, in.Type), append(langs, in.Lang), append(slugs, in.Slug)
			groups = append(groups, before[i].TranslationGroup)
		}
	}
	if len(groups) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `WITH addresses AS (SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::uuid[]) a (type, lang, slug, translation_group)) `+
		lockAddressesSQL, types, langs, slugs, groups)
	return err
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

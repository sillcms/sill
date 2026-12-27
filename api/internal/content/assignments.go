package content

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// ErrAssigneeNotFound is returned when the user to remove is neither the
// entry's editor nor its reviewer.
var ErrAssigneeNotFound = db.NotFound("the user is not assigned to this entry")

// Assignment says who edits and who reviews an entry, and when it is due.
type Assignment struct {
	EntryID      uuid.UUID  `json:"entry_id"`
	EditorID     *uuid.UUID `json:"editor_id"`
	EditorName   *string    `json:"editor_name"`
	ReviewerID   *uuid.UUID `json:"reviewer_id"`
	ReviewerName *string    `json:"reviewer_name"`
	DueAt        *time.Time `json:"due_at"`
	AssignedBy   *uuid.UUID `json:"assigned_by"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// AssignmentInput replaces an entry's assignment; a nil field clears it.
type AssignmentInput struct {
	EditorID   *uuid.UUID `json:"editor_id"`
	ReviewerID *uuid.UUID `json:"reviewer_id"`
	DueAt      *time.Time `json:"due_at"`
}

const selectAssignments = `SELECT a.entry_id, a.editor_id, ed.name, a.reviewer_id, rv.name, a.due_at, a.assigned_by, a.created_at, a.updated_at
	FROM entry_assignments a
	LEFT JOIN users ed ON ed.id = a.editor_id
	LEFT JOIN users rv ON rv.id = a.reviewer_id`

func scanAssignment(row pgx.Row) (Assignment, error) {
	var a Assignment
	err := row.Scan(&a.EntryID, &a.EditorID, &a.EditorName, &a.ReviewerID, &a.ReviewerName, &a.DueAt, &a.AssignedBy, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// lockAssignableEntryTx locks the entry and checks that u may edit it. The
// handler authorises on an earlier read that a concurrent publish can make
// stale, so the locked row decides.
func lockAssignableEntryTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User) (authorID *uuid.UUID, status string, err error) {
	err = tx.QueryRow(ctx, `SELECT author_id, status FROM entries WHERE id = $1 FOR SHARE`, entryID).Scan(&authorID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	if !auth.CanEditEntry(u, authorID, status) {
		return nil, "", ErrForbidden
	}
	return authorID, status, nil
}

// checkAssigneeTx returns a ValidationError on field unless userID is an
// active user who may edit an entry with this author and status.
func checkAssigneeTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, field, role string, authorID *uuid.UUID, status string) error {
	u := auth.User{ID: userID}
	err := tx.QueryRow(ctx, `SELECT `+auth.RoleColumn("users.role")+` FROM users WHERE id = $1 AND deactivated_at IS NULL FOR SHARE`, userID).Scan(u.ScanRole())
	if errors.Is(err, pgx.ErrNoRows) {
		return ValidationError{Msg: "unknown " + role, Field: field}
	}
	if err != nil {
		return err
	}
	if !auth.CanEditEntry(&u, authorID, status) {
		return ValidationError{Msg: "the " + role + " cannot edit this entry", Field: field}
	}
	return nil
}

// resetReviewSet ends a review round and drops its decision; $3 is who ended it.
const resetReviewSet = `state = 'draft', note = '', approved_version = NULL, approved_terms_version = NULL,
	decided_by = NULL, decided_at = NULL, reset_by = $3, reset_at = now(), updated_at = now()`

// checkResetTx refuses a change of reviewer that ended a review round when by
// may not save the entry; the caller's transaction then rolls back.
func checkResetTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, by *auth.User, reset pgconn.CommandTag) error {
	if reset.RowsAffected() == 0 {
		return nil
	}
	return CheckSaveTx(ctx, tx, entryID, by)
}

// Assign sets the entry's editor, reviewer and due date, replacing any
// earlier assignment. The caller and each assignee must be users who may edit
// the entry. Setting, changing or clearing the reviewer of an entry with an
// open review round, decided or not, returns it to draft and drops the
// decision, recording by as who ended the round. That stops a scheduled entry
// from going out, so by must then be able to publish it.
func (s *Store) Assign(ctx context.Context, entryID uuid.UUID, in AssignmentInput, by *auth.User) (Assignment, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Assignment, error) {
		authorID, status, err := lockAssignableEntryTx(ctx, tx, entryID, by)
		if err != nil {
			return Assignment{}, err
		}
		for _, who := range []struct {
			id    *uuid.UUID
			field string
			role  string
		}{{in.EditorID, "editor_id", "editor"}, {in.ReviewerID, "reviewer_id", "reviewer"}} {
			if who.id == nil {
				continue
			}
			if err := checkAssigneeTx(ctx, tx, *who.id, who.field, who.role, authorID, status); err != nil {
				return Assignment{}, err
			}
		}
		// A new reviewer means the old one's call, or pending call, is not
		// wanted, so their approval must not open the publish gate.
		reset, err := tx.Exec(ctx, `UPDATE entry_reviews r SET `+resetReviewSet+`
			WHERE r.entry_id = $1 AND r.state <> 'draft'
				AND (SELECT a.reviewer_id FROM entry_assignments a WHERE a.entry_id = $1) IS DISTINCT FROM $2::uuid`,
			entryID, in.ReviewerID, by.ID)
		if err != nil {
			return Assignment{}, err
		}
		if err := checkResetTx(ctx, tx, entryID, by, reset); err != nil {
			return Assignment{}, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO entry_assignments (entry_id, editor_id, reviewer_id, due_at, assigned_by)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (entry_id) DO UPDATE SET editor_id = EXCLUDED.editor_id, reviewer_id = EXCLUDED.reviewer_id,
				due_at = EXCLUDED.due_at, assigned_by = EXCLUDED.assigned_by, updated_at = now()`,
			entryID, in.EditorID, in.ReviewerID, in.DueAt, by.ID); err != nil {
			return Assignment{}, err
		}
		if err := publishReviewChangedTx(ctx, tx, entryID, authorID, by); err != nil {
			return Assignment{}, err
		}
		return scanAssignment(tx.QueryRow(ctx, selectAssignments+` WHERE a.entry_id = $1`, entryID))
	})
}

// Unassign removes userID from the entry's editor and reviewer roles. The
// caller must be a user who may edit the entry. Removing the reviewer of an
// entry with an open review round returns it to draft as Assign does.
func (s *Store) Unassign(ctx context.Context, entryID, userID uuid.UUID, by *auth.User) (Assignment, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Assignment, error) {
		authorID, _, err := lockAssignableEntryTx(ctx, tx, entryID, by)
		if err != nil {
			return Assignment{}, err
		}
		reset, err := tx.Exec(ctx, `UPDATE entry_reviews r SET `+resetReviewSet+`
			FROM entry_assignments a
			WHERE r.entry_id = $1 AND a.entry_id = $1 AND a.reviewer_id = $2 AND r.state <> 'draft'`, entryID, userID, by.ID)
		if err != nil {
			return Assignment{}, err
		}
		if err := checkResetTx(ctx, tx, entryID, by, reset); err != nil {
			return Assignment{}, err
		}
		tag, err := tx.Exec(ctx, `UPDATE entry_assignments
			SET editor_id = NULLIF(editor_id, $2), reviewer_id = NULLIF(reviewer_id, $2), updated_at = now()
			WHERE entry_id = $1 AND (editor_id = $2 OR reviewer_id = $2)`, entryID, userID)
		if err != nil {
			return Assignment{}, err
		}
		if tag.RowsAffected() == 0 {
			return Assignment{}, ErrAssigneeNotFound
		}
		if err := publishReviewChangedTx(ctx, tx, entryID, authorID, by); err != nil {
			return Assignment{}, err
		}
		return scanAssignment(tx.QueryRow(ctx, selectAssignments+` WHERE a.entry_id = $1`, entryID))
	})
}

// assignmentFields copies each entry's editor, reviewer and due date into list.
func (s *Store) assignmentFields(ctx context.Context, list []Entry) ([]Entry, error) {
	if len(list) == 0 {
		return list, nil
	}
	ids := make([]uuid.UUID, len(list))
	for i, e := range list {
		ids[i] = e.ID
	}
	rows, err := s.pool.Query(ctx, selectAssignments+` WHERE a.entry_id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	assigned, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Assignment, error) { return scanAssignment(row) })
	if err != nil {
		return nil, err
	}
	byEntry := make(map[uuid.UUID]Assignment, len(assigned))
	for _, a := range assigned {
		byEntry[a.EntryID] = a
	}
	for i := range list {
		if a, ok := byEntry[list[i].ID]; ok {
			list[i].EditorID = a.EditorID
			list[i].EditorName = a.EditorName
			list[i].ReviewerID = a.ReviewerID
			list[i].ReviewerName = a.ReviewerName
			list[i].DueAt = a.DueAt
		}
	}
	return list, nil
}

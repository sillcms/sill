package content

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// ErrAssigneeNotFound is returned when the user to remove is neither the
// entry's editor nor its reviewer.
var ErrAssigneeNotFound = db.NotFound("the user is not assigned to this entry")

// Assignment says who edits and who reviews an entry, and when it is due.
type Assignment struct {
	EntryID    uuid.UUID  `json:"entry_id"`
	EditorID   *uuid.UUID `json:"editor_id"`
	ReviewerID *uuid.UUID `json:"reviewer_id"`
	DueAt      *time.Time `json:"due_at"`
	AssignedBy *uuid.UUID `json:"assigned_by"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// AssignmentInput replaces an entry's assignment; a nil field clears it.
type AssignmentInput struct {
	EditorID   *uuid.UUID `json:"editor_id"`
	ReviewerID *uuid.UUID `json:"reviewer_id"`
	DueAt      *time.Time `json:"due_at"`
}

const assignmentCols = `entry_id, editor_id, reviewer_id, due_at, assigned_by, created_at, updated_at`

func scanAssignment(row pgx.Row) (Assignment, error) {
	var a Assignment
	err := row.Scan(&a.EntryID, &a.EditorID, &a.ReviewerID, &a.DueAt, &a.AssignedBy, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

// Assign sets the entry's editor, reviewer and due date, replacing any
// earlier assignment. Each assignee must be a user who may edit the entry.
func (s *Store) Assign(ctx context.Context, entryID uuid.UUID, in AssignmentInput, by uuid.UUID) (Assignment, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Assignment, error) {
		var authorID *uuid.UUID
		var status string
		err := tx.QueryRow(ctx, `SELECT author_id, status FROM entries WHERE id = $1 FOR SHARE`, entryID).Scan(&authorID, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return Assignment{}, ErrNotFound
		}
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
			u := auth.User{ID: *who.id}
			err := tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 FOR SHARE`, *who.id).Scan(&u.Role)
			if errors.Is(err, pgx.ErrNoRows) {
				return Assignment{}, ValidationError{Msg: "unknown " + who.role, Field: who.field}
			}
			if err != nil {
				return Assignment{}, err
			}
			if !auth.CanEditEntry(&u, authorID, status) {
				return Assignment{}, ValidationError{Msg: "the " + who.role + " cannot edit this entry", Field: who.field}
			}
		}
		return scanAssignment(tx.QueryRow(ctx, `INSERT INTO entry_assignments (entry_id, editor_id, reviewer_id, due_at, assigned_by)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (entry_id) DO UPDATE SET editor_id = EXCLUDED.editor_id, reviewer_id = EXCLUDED.reviewer_id,
				due_at = EXCLUDED.due_at, assigned_by = EXCLUDED.assigned_by, updated_at = now()
			RETURNING `+assignmentCols, entryID, in.EditorID, in.ReviewerID, in.DueAt, by))
	})
}

// Unassign removes userID from the entry's editor and reviewer roles.
func (s *Store) Unassign(ctx context.Context, entryID, userID uuid.UUID) (Assignment, error) {
	a, err := scanAssignment(s.pool.QueryRow(ctx, `UPDATE entry_assignments
		SET editor_id = NULLIF(editor_id, $2), reviewer_id = NULLIF(reviewer_id, $2), updated_at = now()
		WHERE entry_id = $1 AND (editor_id = $2 OR reviewer_id = $2)
		RETURNING `+assignmentCols, entryID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrAssigneeNotFound
	}
	return a, err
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
	rows, err := s.pool.Query(ctx, `SELECT `+assignmentCols+` FROM entry_assignments WHERE entry_id = ANY($1)`, ids)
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
			list[i].ReviewerID = a.ReviewerID
			list[i].DueAt = a.DueAt
		}
	}
	return list, nil
}

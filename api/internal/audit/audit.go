// Package audit keeps the immutable record of successful admin writes.
package audit

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/db"
)

const (
	ViaAdmin        = "admin"
	ViaAPIToken     = "api_token"
	ViaConnectedApp = "connected_app"
	ViaMCP          = "mcp"
	ViaSystem       = "system"
)

// Cursor is a place in the newest-first audit list.
type Cursor = db.Cursor

type Input struct {
	UserID         uuid.UUID
	ImpersonatorID *uuid.UUID
	// TokenID is the API token, or the connected app's grant, behind the write.
	TokenID    *uuid.UUID
	TokenName  string
	Via        string
	Action     string
	ObjectKind string
	ObjectID   string
	ObjectName string
	Changes    int
	// CoalesceDraft marks repeated saves of one working draft. Saves by the same
	// person in the same way share one row for ten minutes, with Changes counting
	// the saves.
	CoalesceDraft bool
	// DraftID names the draft the save belongs to: only saves of one draft
	// share a row.
	DraftID *uuid.UUID
}

type Person struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type Row struct {
	ID           uuid.UUID `json:"id"`
	Actor        *Person   `json:"actor"`
	Impersonator *Person   `json:"impersonator"`
	// Impersonated stays true when the administrator is gone.
	Impersonated bool       `json:"impersonated"`
	TokenID      *uuid.UUID `json:"token_id"`
	TokenName    string     `json:"token_name"`
	Via          string     `json:"via"`
	Action       string     `json:"action"`
	ObjectKind   string     `json:"object_kind"`
	ObjectID     string     `json:"object_id"`
	ObjectName   string     `json:"object_name"`
	Changes      int        `json:"changes"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type Filter struct {
	// UserID is who wrote, or the administrator who wrote while viewing as them.
	UserID *uuid.UUID
	Action string
	Kind   string
	// Item is text in the object's id or name, in any case.
	Item string
	// HideNames keeps Item from matching a name.
	HideNames bool
	From      *time.Time
	To        *time.Time
}

type Store struct {
	pool *pgxpool.Pool
}

// insertRow records a person who is gone by now as null, as the row of a person
// deleted later is: deleting one's own account is a write too. The lookups lock
// the person, or one who is being deleted would still fail the foreign key.
const insertRow = `INSERT INTO audit_log
	(user_id, impersonator_id, impersonated, token_id, token_name, via, action, object_kind, object_id, object_name, changes, draft_id)
	VALUES ((SELECT id FROM users WHERE id = $1 FOR KEY SHARE), (SELECT id FROM users WHERE id = $2 FOR KEY SHARE), $2 IS NOT NULL, $3, $4, $5, $6, $7, $8, $9, $10, $11)`

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Record appends one successful write. The advisory lock keeps CoalesceDraft
// saves that finish together in one row.
func (s *Store) Record(ctx context.Context, in Input) error {
	if in.UserID == uuid.Nil || in.Action == "" || in.ObjectKind == "" {
		return errors.New("audit record needs a user, action and object kind")
	}
	if in.Changes < 1 {
		in.Changes = 1
	}
	if utf8.RuneCountInString(in.ObjectName) > 200 {
		in.ObjectName = string([]rune(in.ObjectName)[:200])
	}
	if !in.CoalesceDraft {
		_, err := s.pool.Exec(ctx, insertRow,
			in.UserID, in.ImpersonatorID, in.TokenID, in.TokenName, in.Via, in.Action, in.ObjectKind, in.ObjectID, in.ObjectName, in.Changes, in.DraftID)
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		lockKey := in.UserID.String() + "|" + in.Action + "|" + in.ObjectKind + "|" + in.ObjectID
		if err := db.LockTextTx(ctx, tx, "audit_draft", lockKey); err != nil {
			return fmt.Errorf("lock audit draft save: %w", err)
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM audit_log
			WHERE user_id = $1 AND action = $2 AND object_kind = $3 AND object_id = $4
			AND draft_id IS NOT DISTINCT FROM $8
			AND impersonator_id IS NOT DISTINCT FROM $5 AND impersonated = ($5::uuid IS NOT NULL) AND token_id IS NOT DISTINCT FROM $6 AND via = $7
			AND created_at > now() - interval '10 minutes'
			ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE`,
			in.UserID, in.Action, in.ObjectKind, in.ObjectID, in.ImpersonatorID, in.TokenID, in.Via, in.DraftID).Scan(&id)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE audit_log SET object_name = $2, changes = changes + $3, updated_at = clock_timestamp()
				WHERE id = $1`, id, in.ObjectName, in.Changes)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(ctx, insertRow,
			in.UserID, in.ImpersonatorID, in.TokenID, in.TokenName, in.Via, in.Action, in.ObjectKind, in.ObjectID, in.ObjectName, in.Changes, in.DraftID)
		return err
	})
}

// RecordSystemTx appends one write the server made itself, inside the write's
// transaction. It has no person behind it, so actor stays null.
func RecordSystemTx(ctx context.Context, tx pgx.Tx, action, kind, objectID, objectName string, changes int) error {
	if action == "" || kind == "" {
		return errors.New("system audit record needs an action and object kind")
	}
	if changes < 1 {
		changes = 1
	}
	if utf8.RuneCountInString(objectName) > 200 {
		objectName = string([]rune(objectName)[:200])
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_log
		(user_id, impersonator_id, impersonated, token_id, token_name, via, action, object_kind, object_id, object_name, changes)
		VALUES (NULL, NULL, false, NULL, '', $1, $2, $3, $4, $5, $6)`, ViaSystem, action, kind, objectID, objectName, changes)
	return err
}

const rowColumns = `audit_log.id, audit_log.user_id, users.name,
	audit_log.impersonator_id, impersonator.name, audit_log.impersonated,
	audit_log.token_id, audit_log.token_name, audit_log.via, audit_log.action, audit_log.object_kind,
	audit_log.object_id, audit_log.object_name, audit_log.changes, audit_log.created_at, audit_log.updated_at`

func scanRow(row pgx.Row) (Row, error) {
	var out Row
	var actorID, impersonatorID *uuid.UUID
	var actorName, impersonatorName *string
	err := row.Scan(&out.ID, &actorID, &actorName, &impersonatorID, &impersonatorName, &out.Impersonated,
		&out.TokenID, &out.TokenName, &out.Via, &out.Action, &out.ObjectKind, &out.ObjectID, &out.ObjectName,
		&out.Changes, &out.CreatedAt, &out.UpdatedAt)
	if actorID != nil && actorName != nil {
		out.Actor = &Person{ID: *actorID, Name: *actorName}
	}
	if impersonatorID != nil && impersonatorName != nil {
		out.Impersonator = &Person{ID: *impersonatorID, Name: *impersonatorName}
	}
	return out, err
}

// List returns rows newest first. limit is the caller's page size; the store
// reads one more to decide whether the cursor continues.
func (s *Store) List(ctx context.Context, f Filter, after *Cursor, limit int) ([]Row, *Cursor, error) {
	var userID any
	if f.UserID != nil {
		userID = *f.UserID
	}
	var from, to any
	if f.From != nil {
		from = *f.From
	}
	if f.To != nil {
		to = *f.To
	}
	cursorArgs := after.Args()
	rows, err := s.pool.Query(ctx, `SELECT `+rowColumns+`
		FROM audit_log
		LEFT JOIN users ON users.id = audit_log.user_id
		LEFT JOIN users impersonator ON impersonator.id = audit_log.impersonator_id
		WHERE ($1::uuid IS NULL OR audit_log.user_id = $1 OR audit_log.impersonator_id = $1)
		AND ($2 = '' OR audit_log.action = $2)
		AND ($3 = '' OR audit_log.object_kind = $3)
		AND ($4 = '' OR strpos(lower(audit_log.object_id), lower($4)) > 0
			OR (NOT $10 AND strpos(lower(audit_log.object_name), lower($4)) > 0))
		AND ($5::timestamptz IS NULL OR audit_log.created_at >= $5)
		AND ($6::timestamptz IS NULL OR audit_log.created_at < $6)
		AND ($7::timestamptz IS NULL OR audit_log.created_at < $7
			OR (audit_log.created_at = $7 AND audit_log.id > $8::uuid))
		ORDER BY audit_log.created_at DESC, audit_log.id ASC
		LIMIT $9`, userID, f.Action, f.Kind, f.Item, from, to, cursorArgs[0], cursorArgs[1], limit+1, f.HideNames)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := make([]Row, 0, limit)
	for rows.Next() {
		row, err := scanRow(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *Cursor
	if len(out) > limit {
		last := out[limit-1]
		next = &Cursor{At: last.CreatedAt, ID: last.ID}
		out = out[:limit]
	}
	return out, next, nil
}

// DeleteExpired removes rows older than retention and reports how many.
func (s *Store) DeleteExpired(ctx context.Context, retention time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM audit_log WHERE created_at < now() - make_interval(secs => $1)`, retention.Seconds())
	return tag.RowsAffected(), err
}

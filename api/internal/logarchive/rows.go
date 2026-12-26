package logarchive

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type auditRow struct {
	ID             string    `parquet:"id"`
	UserID         *string   `parquet:"user_id,optional"`
	ImpersonatorID *string   `parquet:"impersonator_id,optional"`
	Impersonated   bool      `parquet:"impersonated"`
	TokenID        *string   `parquet:"token_id,optional"`
	TokenName      string    `parquet:"token_name"`
	Via            string    `parquet:"via"`
	Action         string    `parquet:"action"`
	ObjectKind     string    `parquet:"object_kind"`
	ObjectID       string    `parquet:"object_id"`
	ObjectName     string    `parquet:"object_name"`
	DraftID        *string   `parquet:"draft_id,optional"`
	Changes        int32     `parquet:"changes"`
	CreatedAt      time.Time `parquet:"created_at,timestamp(microsecond:utc)"`
	UpdatedAt      time.Time `parquet:"updated_at,timestamp(microsecond:utc)"`
}

type loginRow struct {
	ID        string    `parquet:"id"`
	UserID    *string   `parquet:"user_id,optional"`
	Email     string    `parquet:"email"`
	Success   bool      `parquet:"success"`
	Method    string    `parquet:"method"`
	CreatedAt time.Time `parquet:"created_at,timestamp(microsecond:utc)"`
}

type hitRow struct {
	RedirectID string    `parquet:"redirect_id"`
	Day        time.Time `parquet:"day,date"`
	Hits       int64     `parquet:"hits"`
}

type notFoundRow struct {
	Path string    `parquet:"path"`
	Day  time.Time `parquet:"day,date"`
	Hits int64     `parquet:"hits"`
}

func uuidText(id uuid.UUID) string { return id.String() }

func uuidPtrText(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	text := id.String()
	return &text
}

var zeroUUID = uuid.Nil.String()

var auditSpec = tableSpec[auditRow]{
	name:    "audit_log",
	initial: zeroUUID,
	listDays: `SELECT DISTINCT (created_at AT TIME ZONE 'UTC')::date AS day FROM audit_log
		WHERE (created_at AT TIME ZONE 'UTC')::date < $1::date ORDER BY day LIMIT $2`,
	key: func(r auditRow) string { return r.ID },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after string, limit int) ([]auditRow, error) {
		rows, err := tx.Query(ctx, `SELECT id, user_id, impersonator_id, impersonated, token_id, token_name, via, action,
			object_kind, object_id, object_name, draft_id, changes, created_at, updated_at
			FROM audit_log WHERE (created_at AT TIME ZONE 'UTC')::date = $1::date AND id > $2::uuid
			ORDER BY id LIMIT $3`, day, after, limit)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (auditRow, error) {
			var out auditRow
			var userID, impersonatorID, tokenID, draftID *uuid.UUID
			var plainID uuid.UUID
			err := row.Scan(&plainID, &userID, &impersonatorID, &out.Impersonated, &tokenID, &out.TokenName,
				&out.Via, &out.Action, &out.ObjectKind, &out.ObjectID, &out.ObjectName, &draftID, &out.Changes,
				&out.CreatedAt, &out.UpdatedAt)
			out.ID = uuidText(plainID)
			out.UserID = uuidPtrText(userID)
			out.ImpersonatorID = uuidPtrText(impersonatorID)
			out.TokenID = uuidPtrText(tokenID)
			out.DraftID = uuidPtrText(draftID)
			return out, err
		})
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) error {
		_, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE (created_at AT TIME ZONE 'UTC')::date = $1::date`, day)
		return err
	},
	compareRows: auditRowsEqual,
}

var loginSpec = tableSpec[loginRow]{
	name:    "login_history",
	initial: zeroUUID,
	listDays: `SELECT DISTINCT (created_at AT TIME ZONE 'UTC')::date AS day FROM login_history
		WHERE (created_at AT TIME ZONE 'UTC')::date < $1::date ORDER BY day LIMIT $2`,
	key: func(r loginRow) string { return r.ID },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after string, limit int) ([]loginRow, error) {
		rows, err := tx.Query(ctx, `SELECT id, user_id, email, success, method, created_at
			FROM login_history WHERE (created_at AT TIME ZONE 'UTC')::date = $1::date AND id > $2::uuid
			ORDER BY id LIMIT $3`, day, after, limit)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (loginRow, error) {
			var out loginRow
			var id uuid.UUID
			var userID *uuid.UUID
			err := row.Scan(&id, &userID, &out.Email, &out.Success, &out.Method, &out.CreatedAt)
			out.ID = uuidText(id)
			out.UserID = uuidPtrText(userID)
			return out, err
		})
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) error {
		_, err := tx.Exec(ctx, `DELETE FROM login_history WHERE (created_at AT TIME ZONE 'UTC')::date = $1::date`, day)
		return err
	},
	compareRows: loginRowsEqual,
}

var redirectHitsSpec = tableSpec[hitRow]{
	name:     "redirect_hit_days",
	initial:  zeroUUID,
	listDays: `SELECT DISTINCT day FROM redirect_hit_days WHERE day < $1::date ORDER BY day LIMIT $2`,
	key:      func(r hitRow) string { return r.RedirectID },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after string, limit int) ([]hitRow, error) {
		rows, err := tx.Query(ctx, `SELECT redirect_id, day, hits FROM redirect_hit_days
			WHERE day = $1::date AND redirect_id > $2::uuid ORDER BY redirect_id LIMIT $3`, day, after, limit)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (hitRow, error) {
			var out hitRow
			var id uuid.UUID
			err := row.Scan(&id, &out.Day, &out.Hits)
			out.RedirectID = uuidText(id)
			return out, err
		})
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) error {
		_, err := tx.Exec(ctx, `DELETE FROM redirect_hit_days WHERE day = $1::date`, day)
		return err
	},
	compareRows: hitRowsEqual,
}

var notFoundSpec = tableSpec[notFoundRow]{
	name:     "not_found_events",
	initial:  "",
	listDays: `SELECT DISTINCT day FROM not_found_events WHERE day < $1::date ORDER BY day LIMIT $2`,
	key:      func(r notFoundRow) string { return r.Path },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after string, limit int) ([]notFoundRow, error) {
		rows, err := tx.Query(ctx, `SELECT path, day, hits FROM not_found_events
			WHERE day = $1::date AND path > $2 ORDER BY path LIMIT $3`, day, after, limit)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (notFoundRow, error) {
			var out notFoundRow
			err := row.Scan(&out.Path, &out.Day, &out.Hits)
			return out, err
		})
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) error {
		_, err := tx.Exec(ctx, `DELETE FROM not_found_events WHERE day = $1::date`, day)
		return err
	},
	compareRows: notFoundRowsEqual,
}

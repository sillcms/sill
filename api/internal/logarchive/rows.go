package logarchive

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Yes-or-no columns are stored as 0 or 1. The library fills the unused bits of a
// boolean column with leftover memory, so the same rows would not give the same
// file.
type auditRow struct {
	ID             string    `parquet:"id"`
	UserID         *string   `parquet:"user_id,optional"`
	ImpersonatorID *string   `parquet:"impersonator_id,optional"`
	Impersonated   int32     `parquet:"impersonated"`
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
	ID           string    `parquet:"id"`
	UserID       *string   `parquet:"user_id,optional"`
	Email        string    `parquet:"email"`
	Success      int32     `parquet:"success"`
	Method       string    `parquet:"method"`
	ProviderKey  string    `parquet:"provider_key"`
	ProviderName string    `parquet:"provider_name"`
	CreatedAt    time.Time `parquet:"created_at,timestamp(microsecond:utc)"`
}

// Day counts from 1970-01-01, as Parquet dates do. The library writes a wrong
// date for a time.Time.
type hitRow struct {
	RedirectID string `parquet:"redirect_id"`
	Day        int32  `parquet:"day,date"`
	Hits       int64  `parquet:"hits"`
}

type notFoundRow struct {
	Path string `parquet:"path"`
	Day  int32  `parquet:"day,date"`
	Hits int64  `parquet:"hits"`
}

func uuidText(id uuid.UUID) string { return id.String() }

func uuidPtrText(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	text := id.String()
	return &text
}

func scanAuditRows(rows pgx.Rows) ([]auditRow, error) {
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
		out.CreatedAt, out.UpdatedAt = out.CreatedAt.UTC(), out.UpdatedAt.UTC()
		return out, err
	})
}

func scanLoginRows(rows pgx.Rows) ([]loginRow, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (loginRow, error) {
		var out loginRow
		var id uuid.UUID
		var userID *uuid.UUID
		err := row.Scan(&id, &userID, &out.Email, &out.Success, &out.Method, &out.ProviderKey, &out.ProviderName, &out.CreatedAt)
		out.ID = uuidText(id)
		out.UserID = uuidPtrText(userID)
		out.CreatedAt = out.CreatedAt.UTC()
		return out, err
	})
}

var auditSpec = tableSpec[auditRow]{
	name:     "audit_log",
	firstDay: `SELECT created_at FROM audit_log ORDER BY created_at ASC LIMIT 1`,
	nextDay:  `SELECT created_at FROM audit_log WHERE created_at >= $1 ORDER BY created_at ASC LIMIT 1`,
	key:      func(r auditRow) rowCursor { return rowCursor{at: r.CreatedAt, key: r.ID, valid: true} },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after rowCursor, limit int) ([]auditRow, error) {
		start, end := dayBounds(day)
		query := `SELECT id, user_id, impersonator_id, impersonated::int, token_id, token_name, via, action,
			object_kind, object_id, object_name, draft_id, changes, created_at, updated_at
			FROM audit_log WHERE created_at >= $1 AND created_at < $2
			ORDER BY created_at DESC, id ASC LIMIT $3`
		args := []any{start, end, limit}
		if after.valid {
			query = `SELECT id, user_id, impersonator_id, impersonated::int, token_id, token_name, via, action,
				object_kind, object_id, object_name, draft_id, changes, created_at, updated_at
				FROM audit_log WHERE created_at >= $1 AND created_at < $2
				AND (created_at < $3 OR (created_at = $3 AND id > $4::uuid))
				ORDER BY created_at DESC, id ASC LIMIT $5`
			args = []any{start, end, after.at, after.key, limit}
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		return scanAuditRows(rows)
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) (int64, error) {
		start, end := dayBounds(day)
		tag, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE created_at >= $1 AND created_at < $2`, start, end)
		return tag.RowsAffected(), err
	},
}

var loginSpec = tableSpec[loginRow]{
	name:     "login_history",
	firstDay: `SELECT created_at FROM login_history ORDER BY created_at ASC LIMIT 1`,
	nextDay:  `SELECT created_at FROM login_history WHERE created_at >= $1 ORDER BY created_at ASC LIMIT 1`,
	key:      func(r loginRow) rowCursor { return rowCursor{at: r.CreatedAt, key: r.ID, valid: true} },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after rowCursor, limit int) ([]loginRow, error) {
		start, end := dayBounds(day)
		query := `SELECT id, user_id, email, success::int, method, provider_key, provider_name, created_at
			FROM login_history WHERE created_at >= $1 AND created_at < $2
			ORDER BY created_at DESC, id ASC LIMIT $3`
		args := []any{start, end, limit}
		if after.valid {
			query = `SELECT id, user_id, email, success::int, method, provider_key, provider_name, created_at
				FROM login_history WHERE created_at >= $1 AND created_at < $2
				AND (created_at < $3 OR (created_at = $3 AND id > $4::uuid))
				ORDER BY created_at DESC, id ASC LIMIT $5`
			args = []any{start, end, after.at, after.key, limit}
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		return scanLoginRows(rows)
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) (int64, error) {
		start, end := dayBounds(day)
		tag, err := tx.Exec(ctx, `DELETE FROM login_history WHERE created_at >= $1 AND created_at < $2`, start, end)
		return tag.RowsAffected(), err
	},
}

var redirectHitsSpec = tableSpec[hitRow]{
	name:     "redirect_hit_days",
	firstDay: `SELECT day FROM redirect_hit_days ORDER BY day ASC LIMIT 1`,
	nextDay:  `SELECT day FROM redirect_hit_days WHERE day >= $1 ORDER BY day ASC LIMIT 1`,
	key:      func(r hitRow) rowCursor { return rowCursor{key: r.RedirectID, valid: true} },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after rowCursor, limit int) ([]hitRow, error) {
		query := `SELECT redirect_id, day - DATE '1970-01-01', hits FROM redirect_hit_days
			WHERE day = $1::date ORDER BY redirect_id ASC LIMIT $2`
		args := []any{day, limit}
		if after.valid {
			query = `SELECT redirect_id, day - DATE '1970-01-01', hits FROM redirect_hit_days
				WHERE day = $1::date AND redirect_id > $2::uuid ORDER BY redirect_id ASC LIMIT $3`
			args = []any{day, after.key, limit}
		}
		rows, err := tx.Query(ctx, query, args...)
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
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM redirect_hit_days WHERE day = $1::date`, day)
		return tag.RowsAffected(), err
	},
}

var notFoundSpec = tableSpec[notFoundRow]{
	name:     "not_found_events",
	firstDay: `SELECT day FROM not_found_events ORDER BY day ASC LIMIT 1`,
	nextDay:  `SELECT day FROM not_found_events WHERE day >= $1 ORDER BY day ASC LIMIT 1`,
	key:      func(r notFoundRow) rowCursor { return rowCursor{key: r.Path, valid: true} },
	scanBatch: func(ctx context.Context, tx pgx.Tx, day time.Time, after rowCursor, limit int) ([]notFoundRow, error) {
		query := `SELECT path, day - DATE '1970-01-01', hits FROM not_found_events
			WHERE day = $1::date ORDER BY path ASC LIMIT $2`
		args := []any{day, limit}
		if after.valid {
			query = `SELECT path, day - DATE '1970-01-01', hits FROM not_found_events
				WHERE day = $1::date AND path > $2 ORDER BY path ASC LIMIT $3`
			args = []any{day, after.key, limit}
		}
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (notFoundRow, error) {
			var out notFoundRow
			err := row.Scan(&out.Path, &out.Day, &out.Hits)
			return out, err
		})
	},
	deleteDay: func(ctx context.Context, tx pgx.Tx, day time.Time) (int64, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM not_found_events WHERE day = $1::date`, day)
		return tag.RowsAffected(), err
	},
}

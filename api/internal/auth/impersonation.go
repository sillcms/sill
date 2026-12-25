package auth

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// ImpersonationLimit is how long an administrator may view the admin as
// another user before the session returns to the administrator.
const ImpersonationLimit = 30 * time.Minute

const maxImpersonationReasonRunes = 500

// Why an impersonation ended.
const (
	ImpersonationEndExit           = "exit"
	ImpersonationEndSignOut        = "sign_out"
	ImpersonationEndTimeout        = "timeout"
	ImpersonationEndTargetDisabled = "target_disabled"
)

// Impersonation is one "View as" session: an administrator seeing the admin
// with another user's permissions. The names are copies taken at the start,
// so the record still reads after either user is deleted.
type Impersonation struct {
	ID                uuid.UUID  `json:"id"`
	AdministratorID   uuid.UUID  `json:"administrator_id"`
	AdministratorName string     `json:"administrator_name"`
	TargetID          uuid.UUID  `json:"target_id"`
	TargetName        string     `json:"target_name"`
	Reason            string     `json:"reason"`
	StartedAt         time.Time  `json:"started_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	EndedAt           *time.Time `json:"ended_at"`
	EndCause          string     `json:"end_cause"`
	Active            bool       `json:"active"`
}

const impersonationCols = `i.id, i.administrator_id, i.administrator_name, i.target_id, i.target_name,
	i.reason, i.started_at, i.ended_at, i.end_cause`

func scanImpersonation(row pgx.Row) (Impersonation, error) {
	var imp Impersonation
	err := row.Scan(&imp.ID, &imp.AdministratorID, &imp.AdministratorName, &imp.TargetID, &imp.TargetName,
		&imp.Reason, &imp.StartedAt, &imp.EndedAt, &imp.EndCause)
	if errors.Is(err, pgx.ErrNoRows) {
		return imp, ErrNotFound
	}
	imp.ExpiresAt = imp.StartedAt.Add(ImpersonationLimit)
	imp.Active = imp.EndedAt == nil
	return imp, err
}

// StartImpersonation switches the administrator's session to targetID. The
// administrator's row is locked before the session row, matching the user
// update path that locks a user before deleting their sessions, so the two
// paths cannot deadlock. The lock makes a demotion or deactivation commit
// before the role check or after the start; the session lock keeps two starts
// on one session from both passing, and the target's row is held while it is
// checked for the same reason. Nothing is written to the target's login
// history or sessions.
func (s *Store) StartImpersonation(ctx context.Context, admin *User, sessionID, targetID uuid.UUID, reason string) (Impersonation, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return Impersonation{}, ValidationError{Msg: "a reason is required", Field: "reason"}
	}
	if utf8.RuneCountInString(reason) > maxImpersonationReasonRunes {
		return Impersonation{}, ValidationError{Msg: "reason must be at most 500 characters", Field: "reason"}
	}
	if admin == nil || admin.Role != RoleAdministrator {
		return Impersonation{}, ValidationError{Msg: "only administrators can view as another user"}
	}
	if targetID == admin.ID {
		return Impersonation{}, ValidationError{Msg: "you cannot view as yourself"}
	}
	id, err := db.NewID()
	if err != nil {
		return Impersonation{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Impersonation, error) {
		var adminName string
		err := tx.QueryRow(ctx, `SELECT coalesce(nullif(display_name, ''), name)
			FROM users
			WHERE id = $1 AND role = 'administrator' AND deactivated_at IS NULL
			FOR SHARE`, admin.ID).Scan(&adminName)
		if errors.Is(err, pgx.ErrNoRows) {
			return Impersonation{}, ErrInvalidToken
		}
		if err != nil {
			return Impersonation{}, err
		}
		var activeSession bool
		err = tx.QueryRow(ctx, `SELECT true
			FROM admin_sessions s CROSS JOIN `+oneSessionPolicy+`
			WHERE s.id = $1 AND s.user_id = $2 AND s.second_factor_state = 'verified' AND`+s.activeSession("$3")+`
			FOR UPDATE OF s`, sessionID, admin.ID, s.passkeyRP()).Scan(&activeSession)
		if errors.Is(err, pgx.ErrNoRows) {
			return Impersonation{}, ErrInvalidToken
		}
		if err != nil {
			return Impersonation{}, err
		}
		var targetName, role string
		var active bool
		err = tx.QueryRow(ctx, `SELECT coalesce(nullif(display_name, ''), name), role, deactivated_at IS NULL
			FROM users WHERE id = $1 FOR SHARE`, targetID).Scan(&targetName, &role, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return Impersonation{}, ErrNotFound
		}
		if err != nil {
			return Impersonation{}, err
		}
		if Role(role) == RoleAdministrator {
			return Impersonation{}, ValidationError{Msg: "you cannot view as another administrator"}
		}
		if !active {
			return Impersonation{}, ValidationError{Msg: "you cannot view as a deactivated user"}
		}
		imp, err := scanImpersonation(tx.QueryRow(ctx, `INSERT INTO impersonations AS i
			(id, administrator_id, administrator_name, target_id, target_name, reason, session_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+impersonationCols,
			id, admin.ID, adminName, targetID, targetName, reason, sessionID))
		if db.IsUniqueViolation(err) {
			return Impersonation{}, db.Conflict("this session is already viewing as another user")
		}
		return imp, err
	})
}

// EndImpersonation closes the session's open impersonation, so the session
// resolves to the administrator again. It returns ErrNotFound when the
// session is not impersonating.
func (s *Store) EndImpersonation(ctx context.Context, sessionID uuid.UUID, cause string) (Impersonation, error) {
	return endImpersonation(ctx, s.pool, `i.session_id = $1`, sessionID, cause)
}

// endImpersonation ends the open impersonation matched by where, which takes
// its one value as $1. A timed-out row ends at its limit, not at the moment
// someone noticed.
func endImpersonation(ctx context.Context, q rowQuerier, where string, arg any, cause string) (Impersonation, error) {
	return scanImpersonation(q.QueryRow(ctx, `UPDATE impersonations i
		SET ended_at = LEAST(now(), i.started_at + make_interval(secs => $3)), end_cause = $2
		WHERE `+where+` AND i.ended_at IS NULL RETURNING `+impersonationCols,
		arg, cause, ImpersonationLimit.Seconds()))
}

// resolveImpersonation returns the user an impersonating session acts as. An
// impersonation past its limit, idle for longer than the site policy allows a
// session to be, or whose target was deactivated, deleted or made an
// administrator, is ended here and the administrator is returned.
func (s *Store) resolveImpersonation(ctx context.Context, admin *User, sess *Session) (*User, error) {
	if sess.impersonationID == nil {
		return admin, nil
	}
	imp, err := scanImpersonation(s.pool.QueryRow(ctx, `SELECT `+impersonationCols+`
		FROM impersonations i WHERE i.id = $1 AND i.ended_at IS NULL`, *sess.impersonationID))
	if errors.Is(err, ErrNotFound) {
		return admin, nil
	}
	if err != nil {
		return nil, err
	}
	cause := ""
	var target User
	if sess.idlePastPolicy || !time.Now().Before(imp.ExpiresAt) {
		cause = ImpersonationEndTimeout
	} else {
		var active bool
		var role string
		err := s.pool.QueryRow(ctx, `SELECT `+userCols+`, deactivated_at IS NULL FROM users WHERE id = $1`, imp.TargetID).
			Scan(&target.ID, &target.Email, &target.Name, &role, &target.CreatedAt, &target.UpdatedAt, &target.PublishingWithdrawn, &active)
		target.Role = Role(role)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			cause = ImpersonationEndTargetDisabled
		case err != nil:
			return nil, err
		case !active || target.Role == RoleAdministrator:
			cause = ImpersonationEndTargetDisabled
		}
	}
	if cause != "" {
		_, err := endImpersonation(ctx, s.pool, `i.id = $1`, imp.ID, cause)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return admin, nil
	}
	sess.Impersonation = &imp
	return &target, nil
}

// ListImpersonations returns impersonations newest first, open ones included.
// It first closes the open rows whose session is gone, whose time is up or
// whose target can no longer be viewed, so the list never shows a stale one
// as active.
func (s *Store) ListImpersonations(ctx context.Context, limit, offset int) ([]Impersonation, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE impersonations i SET
			ended_at = LEAST(now(), i.started_at + make_interval(secs => $1)),
			end_cause = CASE
				WHEN i.started_at + make_interval(secs => $1) <= now() THEN 'timeout'
				WHEN i.session_id IS NULL THEN 'sign_out'
				ELSE 'target_disabled' END
		WHERE i.ended_at IS NULL AND (i.session_id IS NULL
			OR i.started_at + make_interval(secs => $1) <= now()
			OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id = i.target_id
				AND u.deactivated_at IS NULL AND u.role <> 'administrator'))`,
		ImpersonationLimit.Seconds()); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+impersonationCols+` FROM impersonations i
		ORDER BY i.started_at DESC, i.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Impersonation, error) {
		return scanImpersonation(row)
	})
}

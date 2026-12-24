package db

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNotFound and ErrConflict are the kinds the HTTP layer maps to 404 and
// 409. Domain packages do not return them bare: they declare their own
// sentinels with NotFound and Conflict, so callers can still tell a missing
// term from a missing entry.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type kindError struct {
	msg  string
	kind error
}

func (e *kindError) Error() string { return e.msg }
func (e *kindError) Unwrap() error { return e.kind }

// NotFound returns a new sentinel whose message is msg and that matches
// ErrNotFound under errors.Is.
func NotFound(msg string) error { return &kindError{msg: msg, kind: ErrNotFound} }

// Conflict returns a new sentinel whose message is msg and that matches
// ErrConflict under errors.Is. The message is shown to API callers.
func Conflict(msg string) error { return &kindError{msg: msg, kind: ErrConflict} }

// SQLState returns the PostgreSQL error code carried by err, or "".
func SQLState(err error) string {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code
	}
	return ""
}

// Constraint returns the name of the constraint err violated, or "".
func Constraint(err error) string {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.ConstraintName
	}
	return ""
}

func IsUniqueViolation(err error) bool     { return SQLState(err) == "23505" }
func IsForeignKeyViolation(err error) bool { return SQLState(err) == "23503" }
func IsCheckViolation(err error) bool      { return SQLState(err) == "23514" }

// IsUnstorableText reports whether PostgreSQL refused a value because it holds
// a NUL character or bytes that are not UTF-8, which text and jsonb can't store.
func IsUnstorableText(err error) bool {
	state := SQLState(err)
	return state == "22021" || state == "22P05"
}

// IsDeadlock reports whether PostgreSQL ended a transaction to break a deadlock.
func IsDeadlock(err error) bool { return SQLState(err) == "40P01" }

// IsLockTimeout reports whether a statement gave up waiting for a lock.
func IsLockTimeout(err error) bool { return SQLState(err) == "55P03" }

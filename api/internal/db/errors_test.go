package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSQLStateHelpers(t *testing.T) {
	unique := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: "terms_slug"})
	if got := SQLState(unique); got != "23505" {
		t.Errorf("SQLState = %q, want 23505", got)
	}
	if got := Constraint(unique); got != "terms_slug" {
		t.Errorf("Constraint = %q, want terms_slug", got)
	}
	if !IsUniqueViolation(unique) || IsForeignKeyViolation(unique) || IsCheckViolation(unique) {
		t.Error("23505 classified wrongly")
	}
	if !IsForeignKeyViolation(&pgconn.PgError{Code: "23503"}) {
		t.Error("23503 is not a foreign key violation")
	}
	if !IsCheckViolation(&pgconn.PgError{Code: "23514"}) {
		t.Error("23514 is not a check violation")
	}
	plain := errors.New("23505")
	if SQLState(plain) != "" || Constraint(plain) != "" || IsUniqueViolation(plain) {
		t.Error("a non-PostgreSQL error reported a SQLSTATE")
	}
}

func TestKindSentinels(t *testing.T) {
	a, b := NotFound("not found"), NotFound("not found")
	if !errors.Is(a, ErrNotFound) || errors.Is(a, ErrConflict) {
		t.Error("NotFound does not match only ErrNotFound")
	}
	if errors.Is(a, b) {
		t.Error("two NotFound sentinels with the same message match each other")
	}
	c := Conflict("slug taken")
	if !errors.Is(fmt.Errorf("create: %w", c), ErrConflict) || c.Error() != "slug taken" {
		t.Errorf("Conflict = %q, does not match ErrConflict when wrapped", c)
	}
}

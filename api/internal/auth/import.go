package auth

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// ImportUser is one account carried over from another system with its
// password hash as that system stored it. An empty PasswordHash creates the
// account without a password.
type ImportUser struct {
	Email        string
	Name         string
	Role         Role
	PasswordHash string
}

// ImportedUser is the account an import wrote or found for one ImportUser.
type ImportedUser struct {
	ID                 uuid.UUID
	Email              string
	Existing           bool
	NeedsPasswordReset bool
}

// ImportUsers creates the users in one transaction and returns the emails it
// skipped because an account with that email already exists, so an import can
// be run again after a partial migration. needsPasswordReset lists imported
// users created without a usable password; they need a reset before they can
// sign in. Imported hashes in an older format are replaced with the native
// hash at the user's first sign-in.
func (s *Store) ImportUsers(ctx context.Context, users []ImportUser) (imported int, existing, needsPasswordReset []string, err error) {
	importedUsers, err := s.ImportUsersDetailed(ctx, users)
	if err != nil {
		return 0, nil, nil, err
	}
	for _, u := range importedUsers {
		switch {
		case u.Existing:
			existing = append(existing, u.Email)
		default:
			imported++
		}
		if u.NeedsPasswordReset {
			needsPasswordReset = append(needsPasswordReset, u.Email)
		}
	}
	return imported, existing, needsPasswordReset, nil
}

// ImportUsersDetailed is ImportUsers with each account's id and outcome.
func (s *Store) ImportUsersDetailed(ctx context.Context, users []ImportUser) ([]ImportedUser, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]ImportedUser, error) {
		return s.ImportUsersDetailedTx(ctx, tx, users)
	})
}

// ImportUsersDetailedTx is ImportUsersDetailed inside the caller's
// transaction, so a migration can commit each account atomically with the
// source-ID map row that owns it.
func (s *Store) ImportUsersDetailedTx(ctx context.Context, tx pgx.Tx, users []ImportUser) ([]ImportedUser, error) {
	users = slices.Clone(users)
	passwordHashes := make([]*string, len(users))
	reset := make([]bool, len(users))
	for i := range users {
		u := &users[i]
		u.Email = normalizeEmail(u.Email)
		u.Name = strings.TrimSpace(u.Name)
		if err := validateUserInput(u.Email, u.Name, u.Role); err != nil {
			return nil, err
		}
		if u.PasswordHash == "" {
			reset[i] = true
			continue
		}
		if cost, ok := bcryptHashCost(u.PasswordHash); ok && cost > maxBcryptCost {
			reset[i] = true
			continue
		}
		if !isImportablePasswordHash(u.PasswordHash) {
			return nil, ValidationError{Msg: "password hash for " + u.Email + " is not a format Sill can check", Field: "password_hash"}
		}
		passwordHashes[i] = &u.PasswordHash
	}
	out := make([]ImportedUser, 0, len(users))
	for i, u := range users {
		id, err := db.NewID()
		if err != nil {
			return nil, err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, role, password_hash, password_changed_at)
			VALUES ($1, $2, $3, $4, $5, CASE WHEN $5::text IS NULL THEN NULL ELSE now() END) ON CONFLICT (email) DO NOTHING`,
			id, u.Email, u.Name, string(u.Role), passwordHashes[i])
		if err != nil {
			return nil, err
		}
		imported := ImportedUser{ID: id, Email: u.Email, NeedsPasswordReset: reset[i]}
		if tag.RowsAffected() == 0 {
			if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, u.Email).Scan(&imported.ID); err != nil {
				return nil, err
			}
			imported.Existing = true
			imported.NeedsPasswordReset = false
		}
		out = append(out, imported)
	}
	return out, nil
}

// CanImportPasswordHash reports whether encoded is a password hash format
// Sill's sign-in can check or safely carry until a reset.
func CanImportPasswordHash(encoded string) bool {
	return isImportablePasswordHash(encoded)
}

func isImportablePasswordHash(encoded string) bool {
	if isPHPassHash(encoded) || isWordPressBcryptHash(encoded) || isBcryptHash(encoded) {
		return true
	}
	_, ok := parseArgon2idHash(encoded)
	return ok
}

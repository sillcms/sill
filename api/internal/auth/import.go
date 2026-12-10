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
// password hash as that system stored it.
type ImportUser struct {
	Email        string
	Name         string
	Role         Role
	PasswordHash string
}

// ImportUsers creates the users in one transaction and returns the emails it
// skipped because an account with that email already exists, so an import can
// be run again after a partial migration. Imported hashes in an older format
// are replaced with the native hash at the user's first sign-in.
func (s *Store) ImportUsers(ctx context.Context, users []ImportUser) (imported int, existing []string, err error) {
	users = slices.Clone(users)
	for i := range users {
		u := &users[i]
		u.Email = normalizeEmail(u.Email)
		u.Name = strings.TrimSpace(u.Name)
		if err := validateUserInput(u.Email, u.Name, u.Role); err != nil {
			return 0, nil, err
		}
		if !isImportablePasswordHash(u.PasswordHash) {
			return 0, nil, ValidationError{Msg: "password hash for " + u.Email + " is not a format Sill can check", Field: "password_hash"}
		}
	}
	type result struct {
		imported int
		existing []string
	}
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (result, error) {
		var r result
		for _, u := range users {
			tag, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, role, password_hash)
				VALUES ($1, $2, $3, $4, $5) ON CONFLICT (email) DO NOTHING`,
				uuid.New(), u.Email, u.Name, string(u.Role), u.PasswordHash)
			if err != nil {
				return result{}, err
			}
			if tag.RowsAffected() == 0 {
				r.existing = append(r.existing, u.Email)
				continue
			}
			r.imported++
		}
		return r, nil
	})
	return res.imported, res.existing, err
}

func isImportablePasswordHash(encoded string) bool {
	if isPHPassHash(encoded) || isWordPressBcryptHash(encoded) || isBcryptHash(encoded) {
		return true
	}
	_, ok := parseArgon2idHash(encoded)
	return ok
}

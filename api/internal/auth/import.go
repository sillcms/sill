package auth

import (
	"context"
	"slices"
	"strings"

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
// be run again after a partial migration. needsPasswordReset lists imported
// users whose bcrypt cost exceeds Sill's cap; they are created without a
// password. Imported hashes in an older format are replaced with the native
// hash at the user's first sign-in.
func (s *Store) ImportUsers(ctx context.Context, users []ImportUser) (imported int, existing, needsPasswordReset []string, err error) {
	users = slices.Clone(users)
	passwordHashes := make([]*string, len(users))
	reset := make([]bool, len(users))
	for i := range users {
		u := &users[i]
		u.Email = normalizeEmail(u.Email)
		u.Name = strings.TrimSpace(u.Name)
		if err := validateUserInput(u.Email, u.Name, u.Role); err != nil {
			return 0, nil, nil, err
		}
		if cost, ok := bcryptHashCost(u.PasswordHash); ok && cost > maxBcryptCost {
			reset[i] = true
			continue
		}
		if !isImportablePasswordHash(u.PasswordHash) {
			return 0, nil, nil, ValidationError{Msg: "password hash for " + u.Email + " is not a format Sill can check", Field: "password_hash"}
		}
		passwordHashes[i] = &u.PasswordHash
	}
	type result struct {
		imported           int
		existing           []string
		needsPasswordReset []string
	}
	res, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (result, error) {
		var r result
		for i, u := range users {
			id, err := db.NewID()
			if err != nil {
				return result{}, err
			}
			tag, err := tx.Exec(ctx, `INSERT INTO users (id, email, name, role, password_hash, password_changed_at)
				VALUES ($1, $2, $3, $4, $5, CASE WHEN $5::text IS NULL THEN NULL ELSE now() END) ON CONFLICT (email) DO NOTHING`,
				id, u.Email, u.Name, string(u.Role), passwordHashes[i])
			if err != nil {
				return result{}, err
			}
			if tag.RowsAffected() == 0 {
				r.existing = append(r.existing, u.Email)
				continue
			}
			r.imported++
			if reset[i] {
				r.needsPasswordReset = append(r.needsPasswordReset, u.Email)
			}
		}
		return r, nil
	})
	return res.imported, res.existing, res.needsPasswordReset, err
}

func isImportablePasswordHash(encoded string) bool {
	if isPHPassHash(encoded) || isWordPressBcryptHash(encoded) || isBcryptHash(encoded) {
		return true
	}
	_, ok := parseArgon2idHash(encoded)
	return ok
}

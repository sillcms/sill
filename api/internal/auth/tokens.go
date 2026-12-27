package auth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
)

// TokenAccess is what a personal API token may do with the capabilities it has.
type TokenAccess string

const (
	AccessRead      TokenAccess = "read"
	AccessReadWrite TokenAccess = "read_write"
)

// TokenExpiryReminder is how long before expiry a token is reported as
// expiring soon.
const TokenExpiryReminder = 7 * 24 * time.Hour

func expiresSoon(expiresAt *time.Time, now time.Time) bool {
	return expiresAt != nil && expiresAt.After(now) && expiresAt.Sub(now) <= TokenExpiryReminder
}

// NewToken describes a personal API token to create. An empty Access means
// read and write; nil Scopes keeps every capability of the owner's role.
type NewToken struct {
	Name      string
	ExpiresAt *time.Time
	Access    TokenAccess
	Scopes    []string
}

// OwnedToken is a token with its owner, for the site-wide token list.
type OwnedToken struct {
	Token
	OwnerName  string `json:"owner_name"`
	OwnerEmail string `json:"owner_email"`
}

// IssueToken returns the plaintext token once plus its stored metadata. The
// database only receives the token's SHA-256 hash. Scopes must be
// capabilities the owner's role has now; Has also intersects them with the
// role on every request, so a later demotion still narrows the token.
func (s *Store) IssueToken(ctx context.Context, userID uuid.UUID, via Credential, spec NewToken) (string, Token, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if err := validTokenName(spec.Name); err != nil {
		return "", Token{}, err
	}
	if spec.ExpiresAt != nil && !spec.ExpiresAt.After(time.Now()) {
		return "", Token{}, ValidationError{Msg: "expires_at must be in the future", Field: "expires_at"}
	}
	if spec.Access == "" {
		spec.Access = AccessReadWrite
	}
	if spec.Access != AccessRead && spec.Access != AccessReadWrite {
		return "", Token{}, ValidationError{Msg: "access must be read or read_write", Field: "access"}
	}
	if spec.Scopes != nil {
		if len(spec.Scopes) == 0 {
			return "", Token{}, ValidationError{Msg: "scopes must name at least one capability, or be omitted", Field: "scopes"}
		}
		if _, err := scopeSet(spec.Scopes); err != nil {
			return "", Token{}, ValidationError{Msg: "scopes must be known capabilities", Field: "scopes"}
		}
		spec.Scopes = slices.Compact(slices.Sorted(slices.Values(spec.Scopes)))
	}
	type issued struct {
		plaintext string
		token     Token
	}
	out, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (issued, error) {
		if err := holdSignIns(ctx, tx, userID, via); err != nil {
			return issued{}, err
		}
		var owner User
		err := tx.QueryRow(ctx, `SELECT `+RoleColumn("users.role")+` FROM users WHERE id = $1`, userID).Scan(owner.ScanRole())
		if errors.Is(err, pgx.ErrNoRows) {
			return issued{}, ErrNotFound
		}
		if err != nil {
			return issued{}, err
		}
		for _, name := range spec.Scopes {
			if !owner.grant().has(Capability(name)) {
				return issued{}, ValidationError{Msg: "scopes must be capabilities the owner's role has", Field: "scopes"}
			}
		}
		plaintext, tok, err := s.insertToken(ctx, tx, userID, spec)
		return issued{plaintext, tok}, err
	})
	return out.plaintext, out.token, err
}

// insertToken stores a validated spec, capping its expiry to MaxTokenLifetime.
func (s *Store) insertToken(ctx context.Context, tx pgx.Tx, userID uuid.UUID, spec NewToken) (string, Token, error) {
	if s.MaxTokenLifetime > 0 {
		limit := time.Now().Add(s.MaxTokenLifetime)
		if spec.ExpiresAt == nil || spec.ExpiresAt.After(limit) {
			spec.ExpiresAt = &limit
		}
	}
	plaintext, err := GenerateToken()
	if err != nil {
		return "", Token{}, err
	}
	hash := HashToken(plaintext)
	id, err := db.NewID()
	if err != nil {
		return "", Token{}, err
	}
	tok, err := scanToken(tx.QueryRow(ctx, `INSERT INTO api_tokens
		(id, user_id, name, token_hash, token_prefix, token_last4, access, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING `+tokenCols,
		id, userID, spec.Name, hash[:], TokenPrefix, plaintext[len(plaintext)-4:],
		string(spec.Access), spec.Scopes, spec.ExpiresAt))
	return plaintext, tok, mapErr(err)
}

// RotateToken replaces one of the user's tokens with a new secret. The old
// token stops working in the same transaction that creates the replacement,
// which keeps the name, access and scopes. A token with an expiry gets the
// same lifetime again, counted from now.
func (s *Store) RotateToken(ctx context.Context, userID, tokenID uuid.UUID) (string, Token, error) {
	type issued struct {
		plaintext string
		token     Token
	}
	out, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (issued, error) {
		// A revocation also deletes tokenID, so the DELETE below finds it gone.
		if err := holdSignIns(ctx, tx, userID, Credential{}); err != nil {
			return issued{}, err
		}
		old, err := scanToken(tx.QueryRow(ctx, `DELETE FROM api_tokens WHERE id = $1 AND user_id = $2
			RETURNING `+tokenCols, tokenID, userID))
		if err != nil {
			return issued{}, err
		}
		spec := NewToken{Name: old.Name, Access: old.Access, Scopes: old.Scopes}
		if old.ExpiresAt != nil {
			expires := time.Now().Add(old.ExpiresAt.Sub(old.CreatedAt))
			spec.ExpiresAt = &expires
		}
		plaintext, tok, err := s.insertToken(ctx, tx, userID, spec)
		return issued{plaintext, tok}, err
	})
	return out.plaintext, out.token, err
}

// RenameToken changes the name of one of the user's tokens.
func (s *Store) RenameToken(ctx context.Context, userID, tokenID uuid.UUID, name string) (Token, error) {
	name = strings.TrimSpace(name)
	if err := validTokenName(name); err != nil {
		return Token{}, err
	}
	return scanToken(s.pool.QueryRow(ctx, `UPDATE api_tokens SET name = $3 WHERE id = $1 AND user_id = $2
		RETURNING `+tokenCols, tokenID, userID, name))
}

// ListAllTokens lists every user's tokens with their owners, newest first.
func (s *Store) ListAllTokens(ctx context.Context, limit, offset int) ([]OwnedToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT t.id, t.user_id, t.name, t.token_prefix, t.token_last4, t.access, t.scopes,
			t.last_used_at, t.expires_at, t.created_at, u.name, u.email
		FROM api_tokens t JOIN users u ON u.id = t.user_id
		ORDER BY t.created_at DESC, t.id LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (OwnedToken, error) {
		var t OwnedToken
		var access string
		err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Last4, &access, &t.Scopes,
			&t.LastUsedAt, &t.ExpiresAt, &t.CreatedAt, &t.OwnerName, &t.OwnerEmail)
		t.Access = TokenAccess(access)
		t.ExpiresSoon = expiresSoon(t.ExpiresAt, now)
		return t, err
	})
}

func validTokenName(name string) error {
	if len(name) > 100 {
		return ValidationError{Msg: "token name must be at most 100 characters", Field: "name"}
	}
	return nil
}

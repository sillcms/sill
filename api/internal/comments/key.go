package comments

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

// LoadTokenSigner returns the signer for the database's own form key, which the
// first server to ask makes. The key is stored sealed under sealSecret. After
// sealSecret changes, the stored key can't be opened and a new one replaces it.
func LoadTokenSigner(ctx context.Context, pool *pgxpool.Pool, sealSecret string) (*TokenSigner, error) {
	sum := sha256.Sum256([]byte("sill/comment-form-key/v1\x00" + sealSecret))
	sealer, err := auth.NewSealer(sum[:])
	if err != nil {
		return nil, err
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	aad := sha256.Sum256([]byte("comment_form_key"))
	fresh, err := sealer.Seal(string(key[:]), aad)
	if err != nil {
		return nil, err
	}
	// Servers that start together all read the one row that was inserted.
	if _, err := pool.Exec(ctx, `INSERT INTO comment_form_key (key_sealed) VALUES ($1)
		ON CONFLICT (one) DO NOTHING`, fresh); err != nil {
		return nil, fmt.Errorf("store comment form key: %w", err)
	}
	stored, err := storedFormKey(ctx, pool)
	if err != nil {
		return nil, err
	}
	opened, err := sealer.Open(stored, aad)
	if err != nil {
		// Only the row that failed to open is replaced, so servers agree here too.
		if _, err := pool.Exec(ctx, `UPDATE comment_form_key SET key_sealed = $2 WHERE key_sealed = $1`, stored, fresh); err != nil {
			return nil, fmt.Errorf("replace comment form key: %w", err)
		}
		if stored, err = storedFormKey(ctx, pool); err != nil {
			return nil, err
		}
		if opened, err = sealer.Open(stored, aad); err != nil {
			return nil, fmt.Errorf("open comment form key: %w", err)
		}
	}
	return NewTokenSigner(opened), nil
}

func storedFormKey(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var sealed string
	if err := pool.QueryRow(ctx, `SELECT key_sealed FROM comment_form_key`).Scan(&sealed); err != nil {
		return "", fmt.Errorf("read comment form key: %w", err)
	}
	return sealed, nil
}

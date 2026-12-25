package webhooks

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"gocms/api/internal/auth"
)

// errSecretUnreadable is stored as an endpoint's last error, where whoever
// manages webhooks reads it.
var errSecretUnreadable = errors.New("webhook: the signing secret was sealed with another SESSION_ENCRYPTION_KEY; rotate the secret")

// Secrets seals the endpoints' signing secrets, so the database alone does not
// give anyone the means to forge a delivery.
type Secrets struct {
	sealer *auth.Sealer
}

// NewSecrets derives the sealing key from key with a label of its own, so the
// setting it comes from can serve other purposes too.
func NewSecrets(key string) (*Secrets, error) {
	if key == "" {
		return nil, errors.New("empty webhook secret encryption key")
	}
	sum := sha256.Sum256([]byte("sill/webhook-secret/v1\x00" + key))
	sealer, err := auth.NewSealer(sum[:])
	if err != nil {
		return nil, err
	}
	return &Secrets{sealer: sealer}, nil
}

// seal ties the secret to its endpoint: the result does not open for another.
func (s *Secrets) seal(endpoint uuid.UUID, secret string) (string, error) {
	return s.sealer.Seal(secret, sha256.Sum256(endpoint[:]))
}

// open returns plain when the secret has not been sealed yet.
func (s *Secrets) open(endpoint uuid.UUID, plain, sealed string) (string, error) {
	if sealed == "" {
		return plain, nil
	}
	secret, err := s.sealer.Open(sealed, sha256.Sum256(endpoint[:]))
	if err != nil {
		return "", errSecretUnreadable
	}
	return secret, nil
}

// SealStored seals the secrets that releases before the delivery log stored as
// plain text, and returns how many it sealed.
func (s *Secrets) SealStored(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	rows, err := pool.Query(ctx, `SELECT id, secret FROM webhook_endpoints WHERE secret <> ''`)
	if err != nil {
		return 0, err
	}
	type stored struct {
		ID     uuid.UUID
		Secret string
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stored])
	if err != nil {
		return 0, err
	}
	for i, e := range list {
		sealed, err := s.seal(e.ID, e.Secret)
		if err != nil {
			return i, err
		}
		if _, err := pool.Exec(ctx, `UPDATE webhook_endpoints SET secret_sealed = $3, secret = ''
			WHERE id = $1 AND secret = $2`, e.ID, e.Secret, sealed); err != nil {
			return i, fmt.Errorf("seal webhook secret: %w", err)
		}
	}
	return len(list), nil
}

// newSecret returns 32 random bytes in hex, like the CMS's other tokens.
func newSecret() (string, error) {
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}

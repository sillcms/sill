package auth

import (
	"crypto/sha256"

	"gocms/api/internal/sealing"
)

// RotationKey derives the session-grace sealing key from the configured secret.
func RotationKey(secret string) []byte {
	sum := sha256.Sum256([]byte("go-cms/session-rotation/v1\x00" + secret))
	return sum[:]
}

// Sealer encrypts a successor token kept in a grace row.
type Sealer = sealing.Sealer

func NewSealer(key []byte) (*Sealer, error) {
	return sealing.New(key)
}

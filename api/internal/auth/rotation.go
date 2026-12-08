package auth

import (
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
)

// RotationKey derives the session-grace sealing key from the configured secret.
func RotationKey(secret string) []byte {
	sum := sha256.Sum256([]byte("go-cms/session-rotation/v1\x00" + secret))
	return sum[:]
}

// Sealer encrypts a successor token kept in a grace row. The plaintext layout
// is nonce || ciphertext, base64url encoded.
type Sealer struct {
	aead cipher.AEAD
}

func NewSealer(key []byte) (*Sealer, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts successor bound to the old token hash it replaces.
func (s *Sealer) Seal(successor string, oldHash [32]byte) (string, error) {
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(successor)+s.aead.Overhead())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(successor), oldHash[:])), nil
}

// Open decrypts a sealed successor; it fails for any other old token hash.
func (s *Sealer) Open(sealed string, oldHash [32]byte) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return "", errors.New("invalid sealed token")
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, raw[:n], raw[n:], oldHash[:])
	if err != nil {
		return "", errors.New("invalid sealed token")
	}
	return string(plain), nil
}

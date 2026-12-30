// Package sealing encrypts small write-only secrets bound to the row that owns
// them, so a database copy alone does not disclose them and a ciphertext does
// not open for another row.
package sealing

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
)

// Sealer encrypts a secret. The plaintext layout is nonce || ciphertext,
// base64url encoded.
type Sealer struct {
	aead cipher.AEAD
}

func New(key []byte) (*Sealer, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal encrypts secret bound to owner, such as the hash of the row id.
func (s *Sealer) Seal(secret string, owner [32]byte) (string, error) {
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(secret)+s.aead.Overhead())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, []byte(secret), owner[:])), nil
}

// Open decrypts a sealed secret; it fails for any other owner.
func (s *Sealer) Open(sealed string, owner [32]byte) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return "", errors.New("invalid sealed secret")
	}
	n := s.aead.NonceSize()
	plain, err := s.aead.Open(nil, raw[:n], raw[n:], owner[:])
	if err != nil {
		return "", errors.New("invalid sealed secret")
	}
	return string(plain), nil
}

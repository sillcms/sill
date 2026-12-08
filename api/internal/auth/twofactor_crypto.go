package auth

import (
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

const recoveryCodeLength = 12

type totpCipher struct {
	aead cipher.AEAD
}

func newTOTPCipher(secret string) (*totpCipher, error) {
	if secret == "" {
		return nil, errors.New("empty two-factor encryption key")
	}
	key := sha256.Sum256([]byte(secret))
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, err
	}
	return &totpCipher{aead: aead}, nil
}

func (c *totpCipher) encrypt(plain string) (string, error) {
	nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(plain)+c.aead.Overhead())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(c.aead.Seal(nonce, nonce, []byte(plain), nil)), nil
}

func (c *totpCipher) decrypt(encrypted string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encrypted)
	if err != nil {
		return "", err
	}
	if len(raw) < chacha20poly1305.NonceSizeX {
		return "", errors.New("invalid encrypted two-factor secret")
	}
	n := chacha20poly1305.NonceSizeX
	plain, err := c.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", errors.New("invalid or tampered encrypted two-factor secret")
	}
	return string(plain), nil
}

func generateRecoveryCodes(count int) ([]string, error) {
	codes := make([]string, count)
	byteLen := (recoveryCodeLength*5 + 7) / 8
	for i := range codes {
		b := make([]byte, byteLen)
		if _, err := io.ReadFull(rand.Reader, b); err != nil {
			return nil, err
		}
		codes[i] = strings.ToLower(totpSecretEncoding.EncodeToString(b)[:recoveryCodeLength])
	}
	return codes, nil
}

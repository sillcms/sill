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

// totpCipher seals TOTP secrets under a key derived for two-factor use only.
// legacy is the unlabelled sha256(secret) key earlier releases sealed with; it
// only opens, so those secrets keep working until they are re-sealed.
// https://github.com/sillcms/sill/issues/340
type totpCipher struct {
	aead   cipher.AEAD
	legacy cipher.AEAD
}

// twoFactorKey derives the TOTP sealing key with a purpose label, so a secret
// reused for another setting (RotationKey, the OIDC state key) yields a
// different key.
func twoFactorKey(secret string) []byte {
	sum := sha256.Sum256([]byte("sill/two-factor-secret/v1\x00" + secret))
	return sum[:]
}

func newTOTPCipher(secret string) (*totpCipher, error) {
	if secret == "" {
		return nil, errors.New("empty two-factor encryption key")
	}
	aead, err := chacha20poly1305.NewX(twoFactorKey(secret))
	if err != nil {
		return nil, err
	}
	legacyKey := sha256.Sum256([]byte(secret))
	legacy, err := chacha20poly1305.NewX(legacyKey[:])
	if err != nil {
		return nil, err
	}
	return &totpCipher{aead: aead, legacy: legacy}, nil
}

func (c *totpCipher) encrypt(plain string) (string, error) {
	nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(plain)+c.aead.Overhead())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(c.aead.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// decrypt opens a sealed secret. stale reports that it opened only under the
// legacy key and should be re-sealed with encrypt.
func (c *totpCipher) decrypt(encrypted string) (plain string, stale bool, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(encrypted)
	if err != nil {
		return "", false, err
	}
	if len(raw) < chacha20poly1305.NonceSizeX {
		return "", false, errors.New("invalid encrypted two-factor secret")
	}
	n := chacha20poly1305.NonceSizeX
	if opened, err := c.aead.Open(nil, raw[:n], raw[n:], nil); err == nil {
		return string(opened), false, nil
	}
	if c.legacy != nil {
		if opened, err := c.legacy.Open(nil, raw[:n], raw[n:], nil); err == nil {
			return string(opened), true, nil
		}
	}
	return "", false, errors.New("invalid or tampered encrypted two-factor secret")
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

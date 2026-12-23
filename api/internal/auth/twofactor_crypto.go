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
// legacy is the unlabelled sha256(secret) key releases before #340 sealed
// with. Only reseal and opens use it; a code check never does.
// https://github.com/sillcms/sill/issues/347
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

var errTOTPCiphertext = errors.New("invalid or tampered encrypted two-factor secret")

// decrypt opens a secret sealed under the current key only.
func (c *totpCipher) decrypt(encrypted string) (string, error) {
	return openSealed(c.aead, encrypted)
}

// reseal returns encrypted sealed under the current key when only the legacy
// key opens it. ok is false when the current key already opens it.
func (c *totpCipher) reseal(encrypted string) (sealed string, ok bool, err error) {
	if _, err := openSealed(c.aead, encrypted); err == nil {
		return "", false, nil
	}
	plain, err := openSealed(c.legacy, encrypted)
	if err != nil {
		return "", false, err
	}
	sealed, err = c.encrypt(plain)
	if err != nil {
		return "", false, err
	}
	return sealed, true, nil
}

// opens reports whether the current or the legacy key opens encrypted.
func (c *totpCipher) opens(encrypted string) bool {
	if _, err := openSealed(c.aead, encrypted); err == nil {
		return true
	}
	_, err := openSealed(c.legacy, encrypted)
	return err == nil
}

func openSealed(aead cipher.AEAD, encrypted string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encrypted)
	if err != nil {
		return "", err
	}
	n := chacha20poly1305.NonceSizeX
	if len(raw) < n {
		return "", errTOTPCiphertext
	}
	opened, err := aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", errTOTPCiphertext
	}
	return string(opened), nil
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

package auth

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestGenerateTOTPCodeRFC6238(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	tests := []struct {
		unix int64
		want string
	}{
		{unix: 59, want: "287082"},
		{unix: 1111111109, want: "081804"},
		{unix: 1111111111, want: "050471"},
		{unix: 1234567890, want: "005924"},
		{unix: 2000000000, want: "279037"},
		{unix: 20000000000, want: "353130"},
	}
	for _, tt := range tests {
		got, err := generateTOTPCode(secret, time.Unix(tt.unix, 0))
		if err != nil {
			t.Fatalf("generateTOTPCode(%d): %v", tt.unix, err)
		}
		if got != tt.want {
			t.Errorf("generateTOTPCode(%d) = %q, want %q", tt.unix, got, tt.want)
		}
	}
}

func TestValidTOTPCodeWindowAndInput(t *testing.T) {
	secret, err := generateTOTPSecret()
	if err != nil {
		t.Fatalf("generateTOTPSecret: %v", err)
	}
	now := time.Unix(1_800_000_000, 0)
	code, err := generateTOTPCode(secret, now)
	if err != nil {
		t.Fatalf("generateTOTPCode: %v", err)
	}
	step, ok := validTOTPCode(secret, code, now.Add(29*time.Second))
	if !ok {
		t.Error("current code rejected inside the period")
	}
	if step != int64(now.Unix())/totpPeriodSeconds {
		t.Errorf("matched step = %d, want the code's period", step)
	}
	if _, ok := validTOTPCode(secret, code, now.Add(-30*time.Second)); !ok {
		t.Error("previous-period code rejected")
	}
	if _, ok := validTOTPCode(secret, code, now.Add(61*time.Second)); ok {
		t.Error("code accepted two periods later")
	}
	for _, bad := range []string{"", code + "0", "abcdef"} {
		if _, ok := validTOTPCode(secret, bad, now); ok {
			t.Errorf("invalid code %q accepted", bad)
		}
	}
	if _, ok := validTOTPCode("not base32!", code, now); ok {
		t.Error("code accepted for an invalid secret")
	}
}

func TestTOTPCipherRoundTripAndTamper(t *testing.T) {
	c, err := newTOTPCipher("test-only two-factor key")
	if err != nil {
		t.Fatalf("newTOTPCipher: %v", err)
	}
	encrypted, err := c.encrypt("JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if strings.Contains(encrypted, "JBSWY3DPEHPK3PXP") {
		t.Fatal("ciphertext contains the plaintext secret")
	}
	plain, _, err := c.decrypt(encrypted)
	if err != nil || plain != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("decrypt = %q, %v", plain, err)
	}
	other, err := newTOTPCipher("another test-only key")
	if err != nil {
		t.Fatalf("other cipher: %v", err)
	}
	if _, _, err := other.decrypt(encrypted); err == nil {
		t.Fatal("different key decrypted the secret")
	}
	tampered := []byte(encrypted)
	tampered[len(tampered)-2] ^= 1
	if _, _, err := c.decrypt(string(tampered)); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
	if _, err := newTOTPCipher(""); err == nil {
		t.Fatal("empty encryption key accepted")
	}
}

// sealWithLegacyKey seals plain the way two-factor secrets were sealed before
// their key carried a purpose label: XChaCha20-Poly1305 under sha256(secret).
func sealWithLegacyKey(t *testing.T, secret, plain string) string {
	t.Helper()
	key := sha256.Sum256([]byte(secret))
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		t.Fatalf("legacy cipher: %v", err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("nonce: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plain), nil))
}

func TestTwoFactorKeyIsLabelled(t *testing.T) {
	const secret = "test-only shared key"
	key := twoFactorKey(secret)
	legacy := sha256.Sum256([]byte(secret))
	if bytes.Equal(key, legacy[:]) {
		t.Fatal("two-factor key is the unlabelled sha256 of the secret")
	}
	if bytes.Equal(key, RotationKey(secret)) {
		t.Fatal("two-factor key equals the session-rotation key for the same secret")
	}
}

func TestTOTPCipherOpensLegacyCiphertextAndSealsWithNewKey(t *testing.T) {
	const secret = "test-only two-factor key"
	c, err := newTOTPCipher(secret)
	if err != nil {
		t.Fatalf("newTOTPCipher: %v", err)
	}
	legacySealed := sealWithLegacyKey(t, secret, "JBSWY3DPEHPK3PXP")
	plain, stale, err := c.decrypt(legacySealed)
	if err != nil || plain != "JBSWY3DPEHPK3PXP" || !stale {
		t.Fatalf("decrypt(legacy) = %q, stale %v, %v; want the secret, stale true", plain, stale, err)
	}

	sealed, err := c.encrypt("JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, stale, err := c.decrypt(sealed); err != nil || stale {
		t.Fatalf("decrypt(new) stale %v, %v; want stale false", stale, err)
	}
	legacyOnly := &totpCipher{aead: c.legacy}
	if _, _, err := legacyOnly.decrypt(sealed); err == nil {
		t.Fatal("new ciphertext opened under the legacy key")
	}
}

func TestGenerateRecoveryCodes(t *testing.T) {
	codes, err := generateRecoveryCodes(10)
	if err != nil {
		t.Fatalf("generateRecoveryCodes: %v", err)
	}
	if len(codes) != 10 {
		t.Fatalf("len(codes) = %d, want 10", len(codes))
	}
	seen := map[string]bool{}
	for _, code := range codes {
		if len(code) != recoveryCodeLength || code != strings.ToLower(code) {
			t.Errorf("code %q length/case, want %d lowercase characters", code, recoveryCodeLength)
		}
		if seen[code] {
			t.Errorf("duplicate recovery code %q", code)
		}
		seen[code] = true
	}
}

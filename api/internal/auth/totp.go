package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // RFC 6238 authenticator apps use HMAC-SHA1.
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"io"
	"net/url"
	"time"
)

const (
	totpDigits        = 6
	totpPeriodSeconds = 30
	totpDivisor       = 1_000_000
)

var totpSecretEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func generateTOTPSecret() (string, error) {
	secret := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, secret); err != nil {
		return "", err
	}
	return totpSecretEncoding.EncodeToString(secret), nil
}

func generateTOTPCode(secret string, at time.Time) (string, error) {
	key, err := totpSecretEncoding.DecodeString(secret)
	if err != nil {
		return "", err
	}
	return hotp(key, uint64(at.Unix())/totpPeriodSeconds), nil
}

func validTOTPCode(secret, code string, at time.Time) (int64, bool) {
	key, err := totpSecretEncoding.DecodeString(secret)
	if err != nil || len(code) != totpDigits {
		return 0, false
	}
	counter := int64(at.Unix()) / totpPeriodSeconds
	matched := int64(0)
	ok := false
	for i := int64(-1); i <= 1; i++ {
		if subtle.ConstantTimeCompare([]byte(hotp(key, uint64(counter+i))), []byte(code)) == 1 {
			matched = counter + i
			ok = true
		}
	}
	return matched, ok
}

func totpURI(secret, issuer, email string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(email)
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", issuer)
	v.Set("digits", fmt.Sprintf("%d", totpDigits))
	v.Set("period", fmt.Sprintf("%d", totpPeriodSeconds))
	return fmt.Sprintf("otpauth://totp/%s?%s", label, v.Encode())
}

func hotp(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(buf[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0xf
	code := (uint32(sum[offset])&0x7f)<<24 |
		(uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 |
		(uint32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", code%totpDivisor)
}

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/google/uuid"

	"gocms/api/internal/comments"
	"gocms/api/internal/config"
	"gocms/api/internal/testdb"
)

func TestCommentTokenIsNotSignedWithTheSessionKey(t *testing.T) {
	pool := testdb.Open(t)
	secret, err := sessionEncryptionSecret(config.Config{SessionEncryptionKey: "k7Qm2vX9pLr4TzNw8sBd"})
	if err != nil {
		t.Fatal(err)
	}
	signer, err := comments.LoadTokenSigner(t.Context(), pool, secret)
	if err != nil {
		t.Fatal(err)
	}
	payload, signature, _ := strings.Cut(signer.Sign(uuid.New(), nil), ".")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("k7Qm2vX9pLr4TzNw8sBd"))
	mac.Write([]byte("sill-comment-form-v1\x00"))
	mac.Write(raw)
	if base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) == signature {
		t.Fatal("the token is signed with SESSION_ENCRYPTION_KEY")
	}
}

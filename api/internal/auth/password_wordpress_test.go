package auth

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// From hashcat's example hashes (mode 400, phpass), so the vector does not
// come from the code under test.
const (
	phpassVectorPassword = "hashcat"
	phpassVectorHash     = "$P$984478476IagS59wHZvyQMArzfx58u."
)

func TestVerifyPHPassHash(t *testing.T) {
	if !verifyPassword(phpassVectorPassword, phpassVectorHash) {
		t.Fatal("phpass hash does not verify")
	}
	if verifyPassword(phpassVectorPassword+"x", phpassVectorHash) {
		t.Fatal("a different password verified against the phpass hash")
	}
	if !passwordNeedsRehash(phpassVectorHash) {
		t.Fatal("phpass hash does not need a rehash")
	}
	// Costs outside 2^7..2^16 rounds are refused before any hashing.
	for _, cost := range []string{"/", "F"} {
		if isPHPassHash("$P$" + cost + phpassVectorHash[4:]) {
			t.Fatalf("phpass hash with cost character %q accepted", cost)
		}
	}
}

func TestVerifyWordPressBcryptHash(t *testing.T) {
	// Built as WordPress 6.8 wp_hash_password does: "$wp" + bcrypt of the
	// base64 HMAC-SHA384 of the password keyed with "wp-sha384".
	password := "a WordPress password that is longer than bcrypt's seventy-two byte input limit, by a lot"
	inner, err := bcrypt.GenerateFromPassword([]byte(wordPressPrehash(password)), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	encoded := "$wp" + string(inner)

	if !verifyPassword(password, encoded) {
		t.Fatal("WordPress bcrypt hash does not verify")
	}
	if verifyPassword(password[:72], encoded) {
		t.Fatal("a password sharing the first 72 bytes verified")
	}
	if verifyPassword(wordPressPrehash(password), encoded) {
		t.Fatal("the prehash itself verified as the password")
	}
	if !passwordNeedsRehash(encoded) {
		t.Fatal("WordPress bcrypt hash does not need a rehash")
	}
}

func TestWordPressPrehashKnownValue(t *testing.T) {
	// base64(HMAC-SHA384(key "wp-sha384", "password")), computed with
	// Python's hmac module.
	const want = "ZEIBxmCIjkyF8MNbMmsrJOPmp2/ioyAvd90BaIOY1lr6z3gfcWZusfjOv0kWasvS"
	if got := wordPressPrehash("password"); got != want {
		t.Fatalf("wordPressPrehash() = %q, want %q", got, want)
	}
}

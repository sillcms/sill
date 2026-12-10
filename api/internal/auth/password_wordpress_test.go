package auth

import (
	"strings"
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

func TestVerifyRefusesOversizedPasswordBeforeHashing(t *testing.T) {
	calls := recordPHPassDigests(t)
	long := strings.Repeat("a", maxVerifyPasswordBytes+1)
	encoded := "$P$" + string(phpassVectorHash[3]) + phpassVectorHash[4:12] + phpassEncode64(make([]byte, 16))

	if verifyPassword(long, encoded) {
		t.Fatal("oversized password verified")
	}
	if verifyLoginPassword(long, &encoded) || verifyLoginPassword(long, nil) {
		t.Fatal("oversized login password verified")
	}
	if *calls != 0 {
		t.Fatalf("phpass digests for an oversized password = %d, want 0", *calls)
	}
}

func TestImportRejectsUnusableBcryptAndPHPassHashes(t *testing.T) {
	valid, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !isImportablePasswordHash(string(valid)) || !isImportablePasswordHash("$wp"+string(valid)) {
		t.Fatal("a valid bcrypt hash was refused")
	}
	// Only the cost digits change, so the hash is otherwise well formed.
	tooCostly := string(valid[:4]) + "31" + string(valid[6:])
	for name, encoded := range map[string]string{
		"bcrypt cost 31":           tooCostly,
		"WordPress bcrypt cost 31": "$wp" + tooCostly,
		"truncated bcrypt":         "$2",
		"truncated WordPress":      "$wp$2",
		"short bcrypt":             string(valid[:50]),
		"phpass bad salt":          phpassVectorHash[:5] + "!" + phpassVectorHash[6:],
		"phpass bad digest":        phpassVectorHash[:33] + "*",
	} {
		if isImportablePasswordHash(encoded) {
			t.Errorf("%s: %q accepted", name, encoded)
		}
		if verifyPassword("password", encoded) {
			t.Errorf("%s: %q verified", name, encoded)
		}
	}
}

func TestVerifyLoginPasswordEqualizesPHPassWork(t *testing.T) {
	bcryptHash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	bcryptEncoded := string(bcryptHash)
	phpassEncoded := phpassVectorHash
	for name, encoded := range map[string]*string{
		"unknown user":          nil,
		"wrong phpass password": &phpassEncoded,
		"wrong bcrypt password": &bcryptEncoded,
		"wrong argon2id":        &argon2idVectors[0].hash,
	} {
		t.Run(name, func(t *testing.T) {
			calls := recordPHPassDigests(t)
			if verifyLoginPassword("wrong password", encoded) {
				t.Fatal("wrong password verified")
			}
			if *calls != 1 {
				t.Fatalf("phpass digests = %d, want 1", *calls)
			}
		})
	}
}

func recordPHPassDigests(t *testing.T) *int {
	t.Helper()
	original := phpassDigest
	calls := 0
	phpassDigest = func(salt, password string, rounds int) [16]byte {
		calls++
		return original(salt, password, rounds)
	}
	t.Cleanup(func() { phpassDigest = original })
	return &calls
}

package auth

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

type argon2Call struct {
	timeCost, memory uint32
	threads          uint8
	keyLen           uint32
}

func recordArgon2Calls(t *testing.T) *[]argon2Call {
	t.Helper()
	original := argon2IDKey
	var calls []argon2Call
	argon2IDKey = func(password, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
		calls = append(calls, argon2Call{timeCost: timeCost, memory: memory, threads: threads, keyLen: keyLen})
		return original(password, salt, timeCost, memory, threads, keyLen)
	}
	t.Cleanup(func() { argon2IDKey = original })
	return &calls
}

func legacyBcryptHash(t *testing.T, password string) string {
	t.Helper()
	legacy, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash legacy password: %v", err)
	}
	return string(legacy)
}

func TestVerifyLoginPasswordEqualizesWrongBcryptPassword(t *testing.T) {
	encoded := legacyBcryptHash(t, "correct horse battery")
	calls := recordArgon2Calls(t)

	if verifyLoginPassword("wrong password", &encoded) {
		t.Fatal("wrong bcrypt password verified")
	}
	if len(*calls) != 1 {
		t.Fatalf("argon2 calls for a wrong bcrypt password = %d, want 1", len(*calls))
	}
}

func TestEqualizationArgon2Parameters(t *testing.T) {
	want := argon2Call{timeCost: 1, memory: 64 * 1024, threads: 4, keyLen: 32}
	encoded := legacyBcryptHash(t, "correct horse battery")
	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{name: "new hash", run: func(t *testing.T) {
			if _, err := hashPassword("correct horse battery"); err != nil {
				t.Fatalf("hashPassword: %v", err)
			}
		}},
		{name: "unknown user", run: func(*testing.T) { verifyLoginPassword("wrong password", nil) }},
		{name: "wrong bcrypt password", run: func(*testing.T) { verifyLoginPassword("wrong password", &encoded) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := recordArgon2Calls(t)
			tt.run(t)
			if len(*calls) != 1 {
				t.Fatalf("argon2 calls = %d, want 1", len(*calls))
			}
			if got := (*calls)[0]; got != want {
				t.Fatalf("argon2 parameters = %+v, want %+v", got, want)
			}
		})
	}
}

func TestDummyBcryptHashCost(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(dummyBcryptHash))
	if err != nil {
		t.Fatalf("dummy bcrypt hash does not parse: %v", err)
	}
	if cost != 10 {
		t.Fatalf("dummy bcrypt cost = %d, want 10", cost)
	}
}

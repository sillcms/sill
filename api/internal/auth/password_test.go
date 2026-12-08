package auth

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

var argon2idVectors = []struct{ password, hash string }{
	{"correct-horse-123", "$argon2id$v=19$m=65536,t=1,p=4$AAECAwQFBgcICQoLDA0ODw$SPG1proZW1xdxh+75mkrQcSn8HhDQquWtn4OHnC4pEE"},
	{"pässwörd ✓ 8chars", "$argon2id$v=19$m=65536,t=1,p=4$AAECAwQFBgcICQoLDA0ODw$dqFNjVYnANoLHFDVphy6e2gkhvcpIeKjCLvPYpKcK6Q"},
}

func TestVerifyArgon2idHashes(t *testing.T) {
	for _, v := range argon2idVectors {
		if !verifyPassword(v.password, v.hash) {
			t.Errorf("argon2id hash of %q does not verify", v.password)
		}
		if verifyPassword(v.password+"x", v.hash) || verifyPassword(" "+v.password, v.hash) {
			t.Errorf("a different password verified against the hash of %q", v.password)
		}
	}
}

func TestVerifyArgon2idHashWithDifferentParameters(t *testing.T) {
	password := "correct-horse-123"
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte(password), salt, 2, 1024, 1, 32)
	encoded := formatArgon2idHash(salt, key, 2, 1024, 1)

	if !verifyPassword(password, encoded) {
		t.Fatal("argon2id hash with stored parameters does not verify")
	}
	parsed, ok := parseArgon2idHash(encoded)
	if !ok {
		t.Fatal("argon2id hash does not parse")
	}
	if parsed.timeCost != 2 || parsed.memory != 1024 || parsed.threads != 1 {
		t.Fatalf("parameters = t%d m%d p%d, want t2 m1024 p1", parsed.timeCost, parsed.memory, parsed.threads)
	}
	if !passwordNeedsRehash(encoded) {
		t.Fatal("weaker argon2id parameters do not need a rehash")
	}
}

func TestPasswordNeedsRehashForArgon2idParameters(t *testing.T) {
	salt := make([]byte, passwordSaltLen)
	key := make([]byte, passwordKeyLen)
	tests := []struct {
		name     string
		timeCost uint32
		memory   uint32
		threads  uint8
		want     bool
	}{
		{name: "current", timeCost: argonTime, memory: argonMemory, threads: argonThreads, want: false},
		{name: "lower memory", timeCost: argonTime, memory: argonMemory - 1, threads: argonThreads, want: true},
		{name: "fewer threads", timeCost: argonTime, memory: argonMemory, threads: argonThreads - 1, want: true},
		{name: "stronger", timeCost: argonTime + 1, memory: argonMemory * 2, threads: argonThreads + 1, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := formatArgon2idHash(salt, key, tt.timeCost, tt.memory, tt.threads)
			if got := passwordNeedsRehash(encoded); got != tt.want {
				t.Fatalf("passwordNeedsRehash() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHashPasswordFormat(t *testing.T) {
	hash, err := hashPassword("correct-horse-123")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=1,p=4$") {
		t.Fatalf("hash prefix = %q", hash)
	}
	parts := strings.Split(hash, "$")
	if len(parts) != 6 {
		t.Fatalf("hash has %d PHC fields, want 6", len(parts))
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != passwordSaltLen {
		t.Fatalf("salt decode = %d bytes, %v; want %d", len(salt), err, passwordSaltLen)
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) != passwordKeyLen {
		t.Fatalf("key decode = %d bytes, %v; want %d", len(key), err, passwordKeyLen)
	}
	if !verifyPassword("correct-horse-123", hash) || verifyPassword("correct-horse-124", hash) {
		t.Fatal("argon2id hash does not round-trip")
	}
	other, err := hashPassword("correct-horse-123")
	if err != nil {
		t.Fatal(err)
	}
	if other == hash {
		t.Fatal("two hashes of one password share a salt")
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	valid := argon2idVectors[0].hash
	parts := strings.Split(valid, "$")
	legacyRaw := "0pq3gc4cs1AZli3/kj4U4U+TkzVfu6LFLBmWUJoD/7Xdgyl1ZKH/SN/6evGQeMr3"
	malformed := []string{
		"",
		"not base64!",
		"c2hvcnQ",
		legacyRaw,
		valid + "==",
		"$argon2i$v=19$m=65536,t=1,p=4$" + parts[4] + "$" + parts[5],
		"$argon2id$v=18$m=65536,t=1,p=4$" + parts[4] + "$" + parts[5],
		"$argon2id$v=19$m=1048576,t=1,p=4$" + parts[4] + "$" + parts[5],
		"$argon2id$v=19$m=65536,t=99,p=4$" + parts[4] + "$" + parts[5],
		"$argon2id$v=19$m=65536,t=1,p=99$" + parts[4] + "$" + parts[5],
	}
	for _, encoded := range malformed {
		if verifyPassword("correct-horse-123", encoded) {
			t.Errorf("malformed hash %q verified", encoded)
		}
	}
}

func TestVerifyArgon2idUsesConstantTimeCompare(t *testing.T) {
	original := constantTimeCompare
	calls := 0
	constantTimeCompare = func(a, b []byte) int {
		calls++
		return original(a, b)
	}
	defer func() { constantTimeCompare = original }()

	if !verifyPassword(argon2idVectors[0].password, argon2idVectors[0].hash) {
		t.Fatal("argon2id hash does not verify")
	}
	if calls != 1 {
		t.Fatalf("constant-time compare calls = %d, want 1", calls)
	}
}

func TestVerifyLoginPasswordEqualizesUnknownUser(t *testing.T) {
	originalArgon := argon2IDKey
	originalBcrypt := bcryptCompareHashAndPassword
	argonCalls := 0
	dummyBcryptCalls := 0
	argon2IDKey = func(password, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
		argonCalls++
		return originalArgon(password, salt, timeCost, memory, threads, keyLen)
	}
	bcryptCompareHashAndPassword = func(hash, password []byte) error {
		if string(hash) == dummyBcryptHash {
			dummyBcryptCalls++
		}
		return originalBcrypt(hash, password)
	}
	defer func() {
		argon2IDKey = originalArgon
		bcryptCompareHashAndPassword = originalBcrypt
	}()

	if verifyLoginPassword("correct-horse-123", nil) {
		t.Fatal("login without a stored password verified")
	}
	if argonCalls != 1 || dummyBcryptCalls != 1 {
		t.Fatalf("argon2 and dummy bcrypt calls = %d, %d; want 1, 1", argonCalls, dummyBcryptCalls)
	}
}

func TestVerifyLoginPasswordEqualizesWrongArgon2idPassword(t *testing.T) {
	originalBcrypt := bcryptCompareHashAndPassword
	dummyBcryptCalls := 0
	bcryptCompareHashAndPassword = func(hash, password []byte) error {
		if string(hash) == dummyBcryptHash {
			dummyBcryptCalls++
		}
		return originalBcrypt(hash, password)
	}
	defer func() { bcryptCompareHashAndPassword = originalBcrypt }()

	if verifyLoginPassword("wrong password", &argon2idVectors[0].hash) {
		t.Fatal("wrong argon2id password verified")
	}
	if dummyBcryptCalls != 1 {
		t.Fatalf("dummy bcrypt calls = %d, want 1", dummyBcryptCalls)
	}
}

func TestPwnedPasswordsCheckerFindsOnlyTheSuffix(t *testing.T) {
	password := "a clean password"
	sum := sha1.Sum([]byte(password))
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	type requestInfo struct{ path, userAgent string }
	seen := make(chan requestInfo, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- requestInfo{path: r.URL.Path, userAgent: r.UserAgent()}
		if _, err := fmt.Fprintf(w, "%s:9\r\n%s:4\r\n", strings.Repeat("0", len(key)-5), key[5:]); err != nil {
			return
		}
	}))
	checker := newPwnedPasswordsChecker(server.URL+"/range/", server.Client())
	breached, err := checker.Breached(t.Context(), password)
	if err != nil || !breached {
		t.Fatalf("breached = %v, %v; want true", breached, err)
	}
	request := <-seen
	if request.path != "/range/"+key[:5] {
		t.Errorf("range path = %q, want only the five-character prefix", request.path)
	}
	if request.userAgent == "" {
		t.Error("request has no User-Agent")
	}
	server.Close()

	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := fmt.Fprintf(w, "%s:9\r\n", strings.Repeat("0", len(key)-5)); err != nil {
			return
		}
	}))
	checker = newPwnedPasswordsChecker(server.URL+"/range/", server.Client())
	breached, err = checker.Breached(t.Context(), password)
	server.Close()
	if err != nil || breached {
		t.Fatalf("breached without the suffix = %v, %v; want false", breached, err)
	}
}

func TestPwnedPasswordsCheckerRejectsBadStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	checker := newPwnedPasswordsChecker(server.URL+"/range/", server.Client())
	if breached, err := checker.Breached(t.Context(), "a clean password"); err == nil || breached {
		t.Fatalf("bad status breached = %v, err = %v; want false and an error", breached, err)
	}
}

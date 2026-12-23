package auth

import (
	"encoding/hex"
	"strings"
	"testing"
)

func FuzzCredentialParsing(f *testing.F) {
	for _, seed := range [][2]string{
		{"cms_0000000000000000000000000000000000000000000000000000000000000000", "$argon2id$v=19$m=65536,t=1,p=4$AAECAwQFBgcICQoLDA0ODw$SPG1proZW1xdxh+75mkrQcSn8HhDQquWtn4OHnC4pEE"},
		{"cms_abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghij", "$argon2id$v=19$m=262144,t=8,p=16$AAECAwQFBgcICQoLDA0ODw$SPG1proZW1xdxh+75mkrQcSn8HhDQquWtn4OHnC4pEE"},
		{"cms_", "$argon2id$v=19$m=262145,t=8,p=16$AAECAwQFBgcICQoLDA0ODw$SPG1proZW1xdxh+75mkrQcSn8HhDQquWtn4OHnC4pEE"},
		{"not-a-token", "not-a-hash"},
		{"CMS_0000000000000000000000000000000000000000000000000000000000000000", "$argon2i$v=19$m=65536,t=1,p=4$AAECAwQFBgcICQoLDA0ODw$SPG1proZW1xdxh+75mkrQcSn8HhDQquWtn4OHnC4pEE"},
	} {
		f.Add(seed[0], seed[1])
	}
	f.Fuzz(func(t *testing.T, token, encoded string) {
		if validTokenFormat(token) {
			if len(token) != len(TokenPrefix)+64 || !strings.HasPrefix(token, TokenPrefix) {
				t.Fatalf("accepted malformed token %q", token)
			}
			if _, err := hex.DecodeString(token[len(TokenPrefix):]); err != nil {
				t.Fatalf("accepted token with non-hex secret: %v", err)
			}
		}
		if len(encoded) > 4096 {
			return
		}
		parsed, ok := parseArgon2idHash(encoded)
		if !ok {
			return
		}
		if parsed.timeCost == 0 || parsed.timeCost > maxArgonTime {
			t.Fatalf("accepted argon time cost %d, want 1..%d", parsed.timeCost, maxArgonTime)
		}
		if parsed.memory == 0 || parsed.memory > maxArgonMemory {
			t.Fatalf("accepted argon memory %d, want 1..%d", parsed.memory, maxArgonMemory)
		}
		if parsed.threads == 0 || uint32(parsed.threads) > maxArgonThreads {
			t.Fatalf("accepted argon threads %d, want 1..%d", parsed.threads, maxArgonThreads)
		}
		if len(parsed.salt) < 8 || len(parsed.salt) > maxArgonSaltLen {
			t.Fatalf("accepted argon salt length %d, want 8..%d", len(parsed.salt), maxArgonSaltLen)
		}
		if len(parsed.key) < 16 || len(parsed.key) > maxArgonKeyLen {
			t.Fatalf("accepted argon key length %d, want 16..%d", len(parsed.key), maxArgonKeyLen)
		}
	})
}

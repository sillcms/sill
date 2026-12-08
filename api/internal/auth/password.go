package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const (
	passwordSaltLen = 16
	passwordKeyLen  = 32

	argonTime    uint32 = 1
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 4

	maxArgonTime    uint32 = 8
	maxArgonMemory  uint32 = 256 * 1024
	maxArgonThreads uint32 = 16
	maxArgonSaltLen        = 64
	maxArgonKeyLen         = 64
)

func hashPassword(password string) (string, error) {
	salt := make([]byte, passwordSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := derivePasswordKey(password, salt, argonTime, argonMemory, argonThreads, passwordKeyLen)
	return formatArgon2idHash(salt, key, argonTime, argonMemory, argonThreads), nil
}

func formatArgon2idHash(salt, key []byte, timeCost, memory uint32, threads uint8) string {
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		memory, timeCost, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key))
}

type argon2idHash struct {
	timeCost uint32
	memory   uint32
	threads  uint8
	salt     []byte
	key      []byte
}

func parseArgon2idHash(encoded string) (argon2idHash, bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return argon2idHash{}, false
	}
	settings := strings.Split(parts[3], ",")
	if len(settings) != 3 {
		return argon2idHash{}, false
	}
	memory, ok := parseArgonSetting(settings[0], "m=", maxArgonMemory)
	if !ok {
		return argon2idHash{}, false
	}
	timeCost, ok := parseArgonSetting(settings[1], "t=", maxArgonTime)
	if !ok {
		return argon2idHash{}, false
	}
	threads, ok := parseArgonSetting(settings[2], "p=", maxArgonThreads)
	if !ok {
		return argon2idHash{}, false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > maxArgonSaltLen {
		return argon2idHash{}, false
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > maxArgonKeyLen {
		return argon2idHash{}, false
	}
	return argon2idHash{timeCost: timeCost, memory: memory, threads: uint8(threads), salt: salt, key: key}, true
}

func parseArgonSetting(setting, prefix string, max uint32) (uint32, bool) {
	text, ok := strings.CutPrefix(setting, prefix)
	if !ok || text == "" {
		return 0, false
	}
	value, err := strconv.ParseUint(text, 10, 32)
	if err != nil || value == 0 || value > uint64(max) {
		return 0, false
	}
	return uint32(value), true
}

func verifyPassword(password, encoded string) bool {
	if isBcryptHash(encoded) {
		return bcryptCompareHashAndPassword([]byte(encoded), []byte(password)) == nil
	}
	parsed, ok := parseArgon2idHash(encoded)
	if !ok {
		return false
	}
	key := derivePasswordKey(password, parsed.salt, parsed.timeCost, parsed.memory, parsed.threads, uint32(len(parsed.key)))
	return constantTimeCompare(key, parsed.key) == 1
}

func verifyLoginPassword(password string, encoded *string) bool {
	if encoded == nil {
		equalizePasswordWork(password)
		return false
	}
	if !verifyPassword(password, *encoded) {
		equalizeOtherPasswordWork(password, *encoded)
		return false
	}
	return true
}

func passwordNeedsRehash(encoded string) bool {
	if isBcryptHash(encoded) {
		return true
	}
	parsed, ok := parseArgon2idHash(encoded)
	if !ok {
		return false
	}
	return parsed.timeCost < argonTime || parsed.memory < argonMemory || parsed.threads < argonThreads
}

func isBcryptHash(encoded string) bool {
	return strings.HasPrefix(encoded, "$2")
}

// A syntactically valid bcrypt hash used only for timing work. Invalid logins
// run both password algorithms once because a cheaper algorithm would otherwise
// reveal whether the email has an account.
const dummyBcryptHash = "$2a$10$.ni5/F9gtqGfPozaq6a4POmnjUT86NNu6mLhGAcIAXPFaBddD4The"

var (
	argon2IDKey                  = argon2.IDKey
	bcryptCompareHashAndPassword = bcrypt.CompareHashAndPassword
	constantTimeCompare          = subtle.ConstantTimeCompare
)

func equalizePasswordWork(password string) {
	_ = derivePasswordKey(password, make([]byte, passwordSaltLen), argonTime, argonMemory, argonThreads, passwordKeyLen)
	_ = bcryptCompareHashAndPassword([]byte(dummyBcryptHash), []byte(password))
}

func equalizeOtherPasswordWork(password, encoded string) {
	if isBcryptHash(encoded) {
		_ = derivePasswordKey(password, make([]byte, passwordSaltLen), argonTime, argonMemory, argonThreads, passwordKeyLen)
		return
	}
	_ = bcryptCompareHashAndPassword([]byte(dummyBcryptHash), []byte(password))
}

func derivePasswordKey(password string, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
	return argon2IDKey([]byte(password), salt, timeCost, memory, threads, keyLen)
}

package auth

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha512"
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

// maxVerifyPasswordBytes bounds the password a sign-in attempt may present,
// as WordPress does. New passwords are far shorter (MaxPasswordLength), and
// phpass work grows with password length, so longer input is refused before
// any hashing.
const maxVerifyPasswordBytes = 4096

func verifyPassword(password, encoded string) bool {
	if len(password) > maxVerifyPasswordBytes {
		return false
	}
	if isBcryptHash(encoded) {
		return bcryptCompareHashAndPassword([]byte(encoded), []byte(password)) == nil
	}
	if isWordPressBcryptHash(encoded) {
		return bcryptCompareHashAndPassword([]byte(encoded[len("$wp"):]), []byte(wordPressPrehash(password))) == nil
	}
	if isPHPassHash(encoded) {
		return constantTimeCompare([]byte(phpassHash(password, encoded)), []byte(encoded)) == 1
	}
	parsed, ok := parseArgon2idHash(encoded)
	if !ok {
		return false
	}
	key := derivePasswordKey(password, parsed.salt, parsed.timeCost, parsed.memory, parsed.threads, uint32(len(parsed.key)))
	return constantTimeCompare(key, parsed.key) == 1
}

// verifyLoginPassword refuses an oversized password without any hashing; that
// cost does not depend on the account, so it reveals nothing about it.
func verifyLoginPassword(password string, encoded *string) bool {
	if len(password) > maxVerifyPasswordBytes {
		return false
	}
	if encoded == nil {
		equalizePasswordWork(password, passwordWork{})
		return false
	}
	if !verifyPassword(password, *encoded) {
		equalizePasswordWork(password, passwordWorkOf(*encoded))
		return false
	}
	return true
}

func passwordNeedsRehash(encoded string) bool {
	if isBcryptHash(encoded) || isWordPressBcryptHash(encoded) || isPHPassHash(encoded) {
		return true
	}
	parsed, ok := parseArgon2idHash(encoded)
	if !ok {
		return false
	}
	return parsed.timeCost < argonTime || parsed.memory < argonMemory || parsed.threads < argonThreads
}

// maxBcryptCost caps imported bcrypt work at WordPress's highest standard
// cost. bcrypt honours any encoded cost up to 31, which would let one bad
// export row pin a CPU for days on every sign-in attempt.
const maxBcryptCost = 12

const bcryptAlphabet = "./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func isBcryptHash(encoded string) bool {
	if !strings.HasPrefix(encoded, "$2") {
		return false
	}
	_, ok := usableBcryptCost(encoded)
	return ok
}

// WordPress 6.8 and later store "$wp" followed by a bcrypt hash of the
// base64 HMAC-SHA384 of the password, which keeps long passwords within
// bcrypt's 72-byte limit.
func isWordPressBcryptHash(encoded string) bool {
	if !strings.HasPrefix(encoded, "$wp$2") {
		return false
	}
	_, ok := usableBcryptCost(encoded[len("$wp"):])
	return ok
}

func usableBcryptCost(encoded string) (int, bool) {
	cost, ok := validBcryptCost(encoded)
	return cost, ok && cost <= maxBcryptCost
}

func validBcryptCost(encoded string) (int, bool) {
	if len(encoded) != 60 || encoded[0] != '$' || encoded[1] != '2' || encoded[3] != '$' || encoded[6] != '$' {
		return 0, false
	}
	cost, err := bcrypt.Cost([]byte(encoded))
	if err != nil {
		return 0, false
	}
	for i := 7; i < len(encoded); i++ {
		if strings.IndexByte(bcryptAlphabet, encoded[i]) < 0 {
			return 0, false
		}
	}
	return cost, true
}

func bcryptHashCost(encoded string) (int, bool) {
	if strings.HasPrefix(encoded, "$wp$2") {
		return validBcryptCost(encoded[len("$wp"):])
	}
	if strings.HasPrefix(encoded, "$2") {
		return validBcryptCost(encoded)
	}
	return 0, false
}

func wordPressPrehash(password string) string {
	mac := hmac.New(sha512.New384, []byte("wp-sha384"))
	mac.Write([]byte(password))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// WordPress before 6.8 stored phpass portable hashes: "$P$" (or "$H$" from
// phpBB-era installs), a cost character, an 8-character salt and an iterated
// MD5 digest. phpass allows up to 2^30 rounds, but WordPress uses 2^13 and
// phpBB 2^11; the lower cap keeps one sign-in attempt from tying up a CPU.
func isPHPassHash(encoded string) bool {
	if len(encoded) != 34 || (encoded[:3] != "$P$" && encoded[:3] != "$H$") {
		return false
	}
	for i := 4; i < len(encoded); i++ {
		if strings.IndexByte(phpassAlphabet, encoded[i]) < 0 {
			return false
		}
	}
	countLog2 := strings.IndexByte(phpassAlphabet, encoded[3])
	return countLog2 >= minPHPassCostLog2 && countLog2 <= maxPHPassCostLog2
}

const (
	phpassAlphabet    = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	minPHPassCostLog2 = 7
	maxPHPassCostLog2 = 16
)

func phpassRounds(setting string) int {
	return 1 << strings.IndexByte(phpassAlphabet, setting[3])
}

func phpassHash(password, setting string) string {
	sum := phpassDigest(setting[4:12], password, phpassRounds(setting))
	return setting[:12] + phpassEncode64(sum[:])
}

// phpassMD5 is the only MD5 use in Sill. phpass is built on iterated MD5, so
// checking a password carried over from WordPress before 6.8 needs it; the
// hash is replaced with argon2id at the first successful sign-in. Work is
// bounded by the round cap in isPHPassHash and the password length cap here.
func phpassMD5(salt, password string, rounds int) [md5.Size]byte {
	if len(password) > maxVerifyPasswordBytes {
		return [md5.Size]byte{}
	}
	sum := md5.Sum([]byte(salt + password))
	buf := make([]byte, md5.Size+len(password))
	copy(buf[md5.Size:], password)
	for range rounds {
		copy(buf, sum[:])
		sum = md5.Sum(buf)
	}
	return sum
}

// phpassEncode64 is phpass's own little-endian base64 variant, which differs
// from encoding/base64 in both alphabet and bit order.
func phpassEncode64(input []byte) string {
	var out strings.Builder
	for i := 0; i < len(input); {
		value := int(input[i])
		i++
		out.WriteByte(phpassAlphabet[value&0x3f])
		if i < len(input) {
			value |= int(input[i]) << 8
		}
		out.WriteByte(phpassAlphabet[(value>>6)&0x3f])
		if i >= len(input) {
			break
		}
		i++
		if i < len(input) {
			value |= int(input[i]) << 16
		}
		out.WriteByte(phpassAlphabet[(value>>12)&0x3f])
		if i >= len(input) {
			break
		}
		i++
		out.WriteByte(phpassAlphabet[(value>>18)&0x3f])
	}
	return out.String()
}

// A syntactically valid bcrypt hash at the maximum accepted cost, used only
// for timing work.
const dummyBcryptHash = "$2a$12$.ni5/F9gtqGfPozaq6a4POmnjUT86NNu6mLhGAcIAXPFaBddD4The"

const (
	dummyPHPassSalt   = "dummySlt"
	dummyPHPassRounds = 1 << maxPHPassCostLog2
)

var (
	argon2IDKey                  = argon2.IDKey
	bcryptCompareHashAndPassword = bcrypt.CompareHashAndPassword
	constantTimeCompare          = subtle.ConstantTimeCompare
	phpassDigest                 = phpassMD5
)

type passwordWork struct {
	argon2id     bool
	bcryptCost   int
	phpassRounds int
}

func passwordWorkOf(encoded string) passwordWork {
	if strings.HasPrefix(encoded, "$2") {
		if cost, ok := usableBcryptCost(encoded); ok {
			return passwordWork{bcryptCost: cost}
		}
	}
	if strings.HasPrefix(encoded, "$wp$2") {
		if cost, ok := usableBcryptCost(encoded[len("$wp"):]); ok {
			return passwordWork{bcryptCost: cost}
		}
	}
	if isPHPassHash(encoded) {
		return passwordWork{phpassRounds: phpassRounds(encoded)}
	}
	if _, ok := parseArgon2idHash(encoded); ok {
		return passwordWork{argon2id: true}
	}
	return passwordWork{}
}

// equalizePasswordWork pads a failed attempt to the largest bcrypt and phpass
// cost Sill accepts, so the encoded cost in a stored hash does not change the
// total work an attacker can measure.
func equalizePasswordWork(password string, done passwordWork) {
	if !done.argon2id {
		_ = derivePasswordKey(password, make([]byte, passwordSaltLen), argonTime, argonMemory, argonThreads, passwordKeyLen)
	}
	equalizeBcryptWork(password, done.bcryptCost)
	equalizePHPassWork(password, done.phpassRounds)
}

// A bcrypt at cost n is half the work of one at cost n+1, so one padding call
// at each remaining cost brings the total to one cost-maxBcryptCost check.
func equalizeBcryptWork(password string, costDone int) {
	if costDone == 0 {
		_ = bcryptCompareHashAndPassword([]byte(dummyBcryptHash), []byte(password))
		return
	}
	for cost := costDone; cost < maxBcryptCost; cost++ {
		encoded := dummyBcryptHashAtCost(cost)
		_ = bcryptCompareHashAndPassword([]byte(encoded), []byte(password))
	}
}

func dummyBcryptHashAtCost(cost int) string {
	encoded := []byte(dummyBcryptHash)
	encoded[4] = byte('0' + cost/10)
	encoded[5] = byte('0' + cost%10)
	return string(encoded)
}

func equalizePHPassWork(password string, roundsDone int) {
	if roundsDone == 0 {
		_ = phpassDigest(dummyPHPassSalt, password, dummyPHPassRounds)
		// A known phpass path makes two digest calls, verification then
		// padding, so unknown and non-phpass paths pay the same per-call setup.
		_ = phpassDigest(dummyPHPassSalt, password, 0)
		return
	}
	_ = phpassDigest(dummyPHPassSalt, password, dummyPHPassRounds-roundsDone)
}

func derivePasswordKey(password string, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
	return argon2IDKey([]byte(password), salt, timeCost, memory, threads, keyLen)
}

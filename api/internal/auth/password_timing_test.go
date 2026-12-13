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

func legacyBcryptHash(t *testing.T, password string) string {
	t.Helper()
	legacy, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash legacy password: %v", err)
	}
	return string(legacy)
}

func TestDummyBcryptHashCost(t *testing.T) {
	cost, err := bcrypt.Cost([]byte(dummyBcryptHash))
	if err != nil {
		t.Fatalf("dummy bcrypt hash does not parse: %v", err)
	}
	if cost != maxBcryptCost {
		t.Fatalf("dummy bcrypt cost = %d, want %d", cost, maxBcryptCost)
	}
}

type passwordWorkSample struct {
	bcryptCosts  []int
	bcryptUnits  int
	phpassRounds int
	phpassCalls  int
	argonCalls   []argon2Call
}

func recordPasswordWork(t *testing.T) *passwordWorkSample {
	t.Helper()
	originalArgon := argon2IDKey
	originalBcrypt := bcryptCompareHashAndPassword
	originalPHPass := phpassDigest
	sample := &passwordWorkSample{}
	argon2IDKey = func(password, salt []byte, timeCost, memory uint32, threads uint8, keyLen uint32) []byte {
		sample.argonCalls = append(sample.argonCalls, argon2Call{timeCost: timeCost, memory: memory, threads: threads, keyLen: keyLen})
		return make([]byte, keyLen)
	}
	bcryptCompareHashAndPassword = func(hash, password []byte) error {
		if cost, err := bcrypt.Cost(hash); err == nil {
			sample.bcryptCosts = append(sample.bcryptCosts, cost)
			sample.bcryptUnits += 1 << cost
		}
		return bcrypt.ErrMismatchedHashAndPassword
	}
	phpassDigest = func(salt, password string, rounds int) [16]byte {
		sample.phpassCalls++
		sample.phpassRounds += rounds
		return [16]byte{}
	}
	t.Cleanup(func() {
		argon2IDKey = originalArgon
		bcryptCompareHashAndPassword = originalBcrypt
		phpassDigest = originalPHPass
	})
	return sample
}

func bcryptTestHashAtCost(cost int) string {
	encoded := []byte(dummyBcryptHash)
	encoded[4] = byte('0' + cost/10)
	encoded[5] = byte('0' + cost%10)
	return string(encoded)
}

func phpassTestHashAtCost(t *testing.T, costLog2 int) string {
	t.Helper()
	if costLog2 < 0 || costLog2 >= len(phpassAlphabet) {
		t.Fatalf("phpass test cost log2 = %d", costLog2)
	}
	return phpassVectorHash[:3] + string(phpassAlphabet[costLog2]) + phpassVectorHash[4:]
}

func TestVerifyLoginPasswordPadsImportedHashWorkToFixedEnvelope(t *testing.T) {
	bcrypt4 := bcryptTestHashAtCost(4)
	bcrypt10 := bcryptTestHashAtCost(10)
	bcrypt12 := bcryptTestHashAtCost(12)
	wordPressBcrypt12 := "$wp" + bcrypt12
	phpass7 := phpassTestHashAtCost(t, 7)
	phpass11 := phpassTestHashAtCost(t, 11)
	phpass13 := phpassTestHashAtCost(t, 13)
	phpass16 := phpassTestHashAtCost(t, 16)
	for name, ok := range map[string]bool{
		"bcrypt cost 4":            isBcryptHash(bcrypt4),
		"bcrypt cost 10":           isBcryptHash(bcrypt10),
		"bcrypt cost 12":           isBcryptHash(bcrypt12),
		"WordPress bcrypt cost 12": isWordPressBcryptHash(wordPressBcrypt12),
		"phpass 2^7 rounds":        isPHPassHash(phpass7),
		"phpass 2^11 rounds":       isPHPassHash(phpass11),
		"phpass 2^13 rounds":       isPHPassHash(phpass13),
		"phpass 2^16 rounds":       isPHPassHash(phpass16),
	} {
		if !ok {
			t.Fatalf("%s test hash is not recognized", name)
		}
	}
	tests := []struct {
		name    string
		encoded *string
	}{
		{name: "unknown user"},
		{name: "bcrypt cost 4", encoded: &bcrypt4},
		{name: "bcrypt cost 10", encoded: &bcrypt10},
		{name: "bcrypt cost 12", encoded: &bcrypt12},
		{name: "WordPress bcrypt cost 12", encoded: &wordPressBcrypt12},
		{name: "phpass 2^7 rounds", encoded: &phpass7},
		{name: "phpass 2^11 rounds", encoded: &phpass11},
		{name: "phpass 2^13 rounds", encoded: &phpass13},
		{name: "phpass 2^16 rounds", encoded: &phpass16},
		{name: "argon2id", encoded: &argon2idVectors[0].hash},
	}
	wantArgon := argon2Call{timeCost: argonTime, memory: argonMemory, threads: argonThreads, keyLen: passwordKeyLen}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sample := recordPasswordWork(t)
			if verifyLoginPassword("wrong password", tt.encoded) {
				t.Fatal("wrong password verified")
			}
			if tt.encoded == nil && (len(sample.bcryptCosts) != 1 || sample.bcryptCosts[0] != maxBcryptCost) {
				t.Errorf("unknown-user bcrypt costs = %v, want one cost-%d check", sample.bcryptCosts, maxBcryptCost)
			}
			if want := 1 << maxBcryptCost; sample.bcryptUnits != want {
				t.Errorf("bcrypt work units = %d, want %d", sample.bcryptUnits, want)
			}
			if sample.phpassRounds != dummyPHPassRounds {
				t.Errorf("phpass rounds = %d, want %d", sample.phpassRounds, dummyPHPassRounds)
			}
			if sample.phpassCalls != 2 {
				t.Errorf("phpass digest calls = %d, want 2", sample.phpassCalls)
			}
			if len(sample.argonCalls) != 1 {
				t.Fatalf("argon2 calls = %d, want 1", len(sample.argonCalls))
			}
			if got := sample.argonCalls[0]; got != wantArgon {
				t.Errorf("argon2 parameters = %+v, want %+v", got, wantArgon)
			}
		})
	}
}

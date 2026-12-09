package httpapi_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

const testPasskeyOrigin = "http://localhost"

type testPasskeyCredential struct {
	id      []byte
	key     *ecdsa.PrivateKey
	counter uint32
}

type testAuthenticator struct {
	aaguid [16]byte
}

func newTestAuthenticator(t *testing.T) testAuthenticator {
	t.Helper()
	a := testAuthenticator{}
	if _, err := rand.Read(a.aaguid[:]); err != nil {
		t.Fatalf("generate aaguid: %v", err)
	}
	return a
}

func newTestPasskeyCredential(t *testing.T) *testPasskeyCredential {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate passkey: %v", err)
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		t.Fatalf("generate credential id: %v", err)
	}
	return &testPasskeyCredential{id: id, key: key}
}

type testCreationOptions struct {
	Data struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			User      struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	} `json:"data"`
}

type testAssertionOptions struct {
	Data struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	} `json:"data"`
}

type testClientData struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	Origin    string `json:"origin"`
}

type testEC2KeyInfo struct {
	Type      int64  `cbor:"1,keyasint"`
	Algorithm int64  `cbor:"3,keyasint"`
	Curve     int64  `cbor:"-1,keyasint"`
	X         []byte `cbor:"-2,keyasint"`
	Y         []byte `cbor:"-3,keyasint"`
}

type testAttestationObject struct {
	Format    string                 `cbor:"fmt"`
	AuthData  []byte                 `cbor:"authData"`
	Statement map[string]interface{} `cbor:"attStmt"`
}

func testClientDataJSON(t *testing.T, typ, challenge string) ([]byte, string) {
	t.Helper()
	clientData, err := json.Marshal(testClientData{Type: typ, Challenge: challenge, Origin: testPasskeyOrigin})
	if err != nil {
		t.Fatalf("marshal client data: %v", err)
	}
	return clientData, base64.RawURLEncoding.EncodeToString(clientData)
}

func testCredentialPublicKey(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	encoded, err := webauthncbor.Marshal(testEC2KeyInfo{
		Type:      2,
		Algorithm: -7,
		Curve:     1,
		X:         key.X.FillBytes(make([]byte, 32)),
		Y:         key.Y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		t.Fatalf("encode credential key: %v", err)
	}
	return encoded
}

func testSign(authData, clientData []byte, key *ecdsa.PrivateKey) []byte {
	clientHash := sha256.Sum256(clientData)
	verifyData := append(append([]byte{}, authData...), clientHash[:]...)
	digest := sha256.Sum256(verifyData)
	sig, err := key.Sign(rand.Reader, digest[:], nil)
	if err != nil {
		panic(err)
	}
	return sig
}

func testAuthenticatorData(rpID string, flags byte, counter uint32) []byte {
	rpHash := sha256.Sum256([]byte(rpID))
	out := append([]byte{}, rpHash[:]...)
	out = append(out, flags)
	var count [4]byte
	binary.BigEndian.PutUint32(count[:], counter)
	return append(out, count[:]...)
}

func createTestAttestation(t *testing.T, a testAuthenticator, cred *testPasskeyCredential, beginBody []byte) string {
	t.Helper()
	var opts testCreationOptions
	if err := json.Unmarshal(beginBody, &opts); err != nil {
		t.Fatalf("parse creation options %s: %v", beginBody, err)
	}
	clientData, clientDataEncoded := testClientDataJSON(t, "webauthn.create", opts.Data.PublicKey.Challenge)
	authData := testAuthenticatorData("localhost", 0x45, cred.counter)
	authData = append(authData, a.aaguid[:]...)
	var idLength [2]byte
	binary.BigEndian.PutUint16(idLength[:], uint16(len(cred.id)))
	authData = append(authData, idLength[:]...)
	authData = append(authData, cred.id...)
	authData = append(authData, testCredentialPublicKey(t, cred.key)...)
	attestationObject, err := webauthncbor.Marshal(testAttestationObject{
		Format:   "packed",
		AuthData: authData,
		Statement: map[string]interface{}{
			"alg": int64(-7),
			"sig": testSign(authData, clientData, cred.key),
		},
	})
	if err != nil {
		t.Fatalf("encode attestation object: %v", err)
	}
	credID := base64.RawURLEncoding.EncodeToString(cred.id)
	response := map[string]interface{}{
		"type":  "public-key",
		"id":    credID,
		"rawId": credID,
		"response": map[string]interface{}{
			"attestationObject": base64.RawURLEncoding.EncodeToString(attestationObject),
			"clientDataJSON":    clientDataEncoded,
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]interface{}{},
	}
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal attestation response: %v", err)
	}
	return string(body)
}

func createTestAssertion(t *testing.T, cred *testPasskeyCredential, beginBody []byte, userHandle []byte) string {
	t.Helper()
	var opts testAssertionOptions
	if err := json.Unmarshal(beginBody, &opts); err != nil {
		t.Fatalf("parse assertion options %s: %v", beginBody, err)
	}
	clientData, clientDataEncoded := testClientDataJSON(t, "webauthn.get", opts.Data.PublicKey.Challenge)
	authData := testAuthenticatorData("localhost", 0x05, cred.counter)
	credID := base64.RawURLEncoding.EncodeToString(cred.id)
	response := map[string]interface{}{
		"type":  "public-key",
		"id":    credID,
		"rawId": credID,
		"response": map[string]interface{}{
			"authenticatorData": base64.RawURLEncoding.EncodeToString(authData),
			"clientDataJSON":    clientDataEncoded,
			"signature":         base64.RawURLEncoding.EncodeToString(testSign(authData, clientData, cred.key)),
			"userHandle":        base64.RawURLEncoding.EncodeToString(userHandle),
		},
		"clientExtensionResults": map[string]interface{}{},
	}
	body, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal assertion response: %v", err)
	}
	return string(body)
}

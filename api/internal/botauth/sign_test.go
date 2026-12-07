package botauth

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testSeed() []byte {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	return seed
}

func testKey(t *testing.T) *Key {
	t.Helper()
	key, err := ParseKey(base64.StdEncoding.EncodeToString(testSeed()))
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	return key
}

func TestParseKeyPublishesThumbprintJWK(t *testing.T) {
	key := testKey(t)
	public := key.Public()
	x := base64.RawURLEncoding.EncodeToString(public)
	thumbprint := sha256.Sum256([]byte(`{"crv":"Ed25519","kty":"OKP","x":"` + x + `"}`))
	if want := base64.RawURLEncoding.EncodeToString(thumbprint[:]); key.KeyID() != want {
		t.Fatalf("KeyID = %q, want RFC 7638 thumbprint %q", key.KeyID(), want)
	}

	body, err := key.DirectoryJSON()
	if err != nil {
		t.Fatalf("DirectoryJSON: %v", err)
	}
	var directory struct {
		Keys []struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Kid string `json:"kid"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &directory); err != nil {
		t.Fatalf("directory JSON: %v", err)
	}
	if len(directory.Keys) != 1 {
		t.Fatalf("directory keys = %d, want 1", len(directory.Keys))
	}
	got := directory.Keys[0]
	if got.Kty != "OKP" || got.Crv != "Ed25519" || got.X != x || got.Kid != key.KeyID() {
		t.Fatalf("directory JWK = %+v", got)
	}
	if strings.Contains(string(body), base64.StdEncoding.EncodeToString(testSeed())) {
		t.Fatal("directory contains seed material")
	}
}

func TestParseKeyMatchesRFC7638KnownThumbprint(t *testing.T) {
	key, err := ParseKey("n4Ni+HpISpVObnQMW0wOhCKROaIKqKtW/2ZYb2p9KcU=")
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	if want := "poqkLGiymh_W0uP6PZFw-dvez3QJT5SolqXBCW38r0U"; key.KeyID() != want {
		t.Fatalf("RFC 9421 test key thumbprint = %q, want %q", key.KeyID(), want)
	}
}

func TestParseKeyRejectsBadSeeds(t *testing.T) {
	for _, encoded := range []string{"not base64", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := ParseKey(encoded); err == nil {
			t.Fatalf("ParseKey(%q) succeeded, want error", encoded)
		}
	}
}

func testSignature(t *testing.T, header string) []byte {
	t.Helper()
	value := strings.TrimPrefix(header, signatureLabel+"=:")
	if value == header || !strings.HasSuffix(value, ":") {
		t.Fatalf("Signature = %q, want sig1 byte sequence", header)
	}
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(value, ":"))
	if err != nil || len(signature) != ed25519.SignatureSize {
		t.Fatalf("decode Signature: %v len %d", err, len(signature))
	}
	return signature
}

func TestSignerProducesVerifiableWebBotAuthSignature(t *testing.T) {
	key := testKey(t)
	signer, err := NewSigner(key, "https://site.example")
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, "https://hook.example/deploy", nil)
	if err != nil {
		t.Fatal(err)
	}
	created := time.Unix(1_765_000_000, 0)
	signer.signRequestAt(req, created)

	agent := `sig1="https://site.example/.well-known/http-message-signatures-directory"`
	if got := req.Header.Get("Signature-Agent"); got != agent {
		t.Fatalf("Signature-Agent = %q, want %q", got, agent)
	}
	params := `("@authority" "signature-agent";key="sig1");created=1765000000;expires=1765000300;keyid="` + key.KeyID() + `";alg="ed25519";tag="web-bot-auth"`
	if got, want := req.Header.Get("Signature-Input"), signatureLabel+"="+params; got != want {
		t.Fatalf("Signature-Input = %q, want %q", got, want)
	}
	base := "\"@authority\": hook.example\n" +
		"\"signature-agent\";key=\"sig1\": \"https://site.example/.well-known/http-message-signatures-directory\"\n" +
		"\"@signature-params\": " + params
	signature := testSignature(t, req.Header.Get("Signature"))
	if !ed25519.Verify(key.Public(), []byte(base), signature) {
		t.Fatal("Signature does not verify with the public key")
	}
	changed := strings.Replace(base, `"https://site.example/.well-known/http-message-signatures-directory"`, `"https://attacker.example/.well-known/http-message-signatures-directory"`, 1)
	if ed25519.Verify(key.Public(), []byte(changed), signature) {
		t.Fatal("Signature still verifies after changing Signature-Agent")
	}
}

func TestNewSignerRejectsMissingOrNonOriginSiteURL(t *testing.T) {
	key := testKey(t)
	for _, siteURL := range []string{"", "example.com", "https://example.com/base", "https://example.com/?x=1"} {
		if _, err := NewSigner(key, siteURL); err == nil {
			t.Fatalf("NewSigner(%q) succeeded, want error", siteURL)
		}
	}
}

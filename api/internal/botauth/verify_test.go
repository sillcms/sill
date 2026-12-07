package botauth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func signedBotRequest(t *testing.T, key *Key, directoryURL, target string, created time.Time) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	signer := &Signer{key: key, directoryURL: directoryURL, now: time.Now}
	signer.signRequestAt(req, created)
	return req
}

func tlsDirectoryServer(t *testing.T, key *Key, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	body, err := key.DirectoryJSON()
	if err != nil {
		t.Fatalf("DirectoryJSON: %v", err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != DirectoryPath {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", DirectoryContentType)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func directoryClient(server *httptest.Server) *http.Client {
	client := server.Client()
	client.Timeout = 2 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestVerifyRequestWithKeysAcceptsWebBotAuthDraftVector(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.com/guides", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Signature-Agent", `sig2="https://signature-agent.test"`)
	req.Header.Set("Signature-Input", `sig2=("@authority" "signature-agent";key="sig2");created=1735689600;keyid="poqkLGiymh_W0uP6PZFw-dvez3QJT5SolqXBCW38r0U";alg="ed25519";expires=4889289600;nonce="n9p433xm+NJ3ph3upfBIGmsuwHw387YV7Q/F+6BSpGCVjYCqQw6rznNA8PVVLySrAWsv0hQtFioQb6E1YsauiA==";tag="web-bot-auth"`)
	req.Header.Set("Signature", `sig2=:CGokAoY/FrPpyuzTe1Fb2kLTAH9Idw6qSFd1+D77r1firsMRCxeuLu5e6O+ek3zQgDMAzjiXtLVfqE00xnABCQ==:`)
	keys := []directoryJWK{{
		Kty: "OKP",
		Crv: "Ed25519",
		X:   "JrQLj5P_89iXES9-vFgrIy29clF9CC_oPPsw3c5D0bs",
		Kid: "poqkLGiymh_W0uP6PZFw-dvez3QJT5SolqXBCW38r0U",
	}}
	inputs, err := parseSignatureInput(req.Header.Get("Signature-Input"))
	if err != nil || len(inputs) != 1 {
		t.Fatalf("parse Signature-Input: %v", err)
	}
	signatures, err := parseSignatureHeader(req.Header.Get("Signature"))
	if err != nil {
		t.Fatalf("parse Signature: %v", err)
	}
	// The draft vector expires about a century after it was created, beyond the
	// five-minute window this verifier allows.
	if validSignatureMetadata(inputs[0], time.Unix(1735689601, 0)) {
		t.Fatal("draft vector's century-long window accepted")
	}
	if member, ok := coveredAgentMember(inputs[0]); !ok || member != "sig2" {
		t.Fatalf("covered member = %q, %v; want sig2", member, ok)
	}
	if !verifySignature(req, inputs[0], signatures["sig2"], keys) {
		t.Fatal("draft vector did not verify")
	}
}

func TestSignatureParametersMustHaveTheirRFCTypes(t *testing.T) {
	now := time.Unix(1735689601, 0)
	valid := `sig1=("@authority");created=1735689600;expires=1735689900;keyid="k";alg="ed25519";tag="web-bot-auth"`
	for _, header := range []string{
		valid,
		strings.Replace(valid, `created=1735689600`, `created="1735689600"`, 1),
		strings.Replace(valid, `expires=1735689900`, `expires="1735689900"`, 1),
		strings.Replace(valid, `keyid="k"`, `keyid=k`, 1),
		strings.Replace(valid, `alg="ed25519"`, `alg=ed25519`, 1),
		strings.Replace(valid, `tag="web-bot-auth"`, `tag=web-bot-auth`, 1),
	} {
		inputs, err := parseSignatureInput(header)
		if err != nil || len(inputs) != 1 {
			t.Fatalf("parse %q: %v", header, err)
		}
		if got, want := validSignatureMetadata(inputs[0], now), header == valid; got != want {
			t.Errorf("validSignatureMetadata(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestVerifierAcceptsValidSignatureAndCachesDirectory(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	directoryURL := server.URL + DirectoryPath
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	now := created.Add(2 * time.Minute)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return now }

	for i := 0; i < 2; i++ {
		req := signedBotRequest(t, key, directoryURL, "https://public.example/page", created)
		if err := verifier.VerifyRequest(context.Background(), req); err != nil {
			t.Fatalf("VerifyRequest %d: %v", i, err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("directory fetches = %d, want one cached fetch", got)
	}
}

func TestVerifierRejectsChangedSignedHeader(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	directoryURL := server.URL + DirectoryPath
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }
	req := signedBotRequest(t, key, directoryURL, "https://public.example/page", created)
	req.Header.Set("Signature-Agent", strings.Replace(req.Header.Get("Signature-Agent"), signatureLabel+"=", "other=", 1))

	err := verifier.VerifyRequest(context.Background(), req)
	if !errors.Is(err, ErrBadSignature) {
		t.Fatalf("VerifyRequest error = %v, want ErrBadSignature", err)
	}
}

func TestVerifierRejectsOutsideTimeWindowAndWrongKey(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	directoryURL := server.URL + DirectoryPath
	now := time.Now().Truncate(time.Second)

	for _, tc := range []struct {
		name    string
		created time.Time
	}{
		{"expired", now.Add(-10 * time.Minute)},
		{"future", now.Add(time.Minute)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifier := NewVerifier(directoryClient(server))
			verifier.now = func() time.Time { return now }
			req := signedBotRequest(t, key, directoryURL, "https://public.example/page", tc.created)
			if err := verifier.VerifyRequest(context.Background(), req); !errors.Is(err, ErrBadSignature) {
				t.Fatalf("VerifyRequest error = %v, want ErrBadSignature", err)
			}
		})
	}

	otherSeed := testSeed()
	otherSeed[0] ^= 0xff
	otherKey, err := ParseKey(base64.StdEncoding.EncodeToString(otherSeed))
	if err != nil {
		t.Fatalf("ParseKey other: %v", err)
	}
	created := now.Add(-time.Minute)
	req := signedBotRequest(t, otherKey, directoryURL, "https://public.example/page", created)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return now }
	if err := verifier.VerifyRequest(context.Background(), req); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong-key VerifyRequest error = %v, want ErrBadSignature", err)
	}
}

func TestDefaultVerifierClientHasTenSecondTimeoutAndNoRedirects(t *testing.T) {
	verifier := NewVerifier(nil)
	if verifier.client.Timeout != 10*time.Second {
		t.Fatalf("directory client timeout = %s, want 10s", verifier.client.Timeout)
	}
	if verifier.client.CheckRedirect == nil {
		t.Fatal("directory client follows redirects")
	}
	req, err := http.NewRequest(http.MethodGet, "https://agent.example/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.client.CheckRedirect(req, []*http.Request{req}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirect policy error = %v, want ErrUseLastResponse", err)
	}
}

func TestVerifierRefusesPlainHTTPAgentDirectory(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"keys":[]}`))
	}))
	t.Cleanup(server.Close)
	directoryURL := server.URL + DirectoryPath
	created := time.Now().Add(-time.Minute)
	req := signedBotRequest(t, key, directoryURL, "https://public.example/page", created)
	verifier := NewVerifier(directoryClient(server))

	if err := verifier.VerifyRequest(context.Background(), req); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("VerifyRequest error = %v, want ErrBadSignature", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("plain HTTP directory fetches = %d, want 0", got)
	}
}

func TestVerifierDoesNotFollowDirectoryRedirects(t *testing.T) {
	key := testKey(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com"+DirectoryPath, http.StatusFound)
	}))
	t.Cleanup(server.Close)
	created := time.Now().Add(-time.Minute)
	req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }

	err := verifier.VerifyRequest(context.Background(), req)
	if err == nil || errors.Is(err, ErrBadSignature) {
		t.Fatalf("VerifyRequest error = %v, want a directory fetch failure", err)
	}
}

func TestVerifierRefusesDirectoryOverOneMiB(t *testing.T) {
	key := testKey(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"keys":[]}` + strings.Repeat(" ", maxDirectoryBytes)))
	}))
	t.Cleanup(server.Close)
	created := time.Now().Add(-time.Minute)
	req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }

	err := verifier.VerifyRequest(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("VerifyRequest error = %v, want oversized directory failure", err)
	}
}

func TestDirectoryCacheNeverExceedsOneHundredDirectories(t *testing.T) {
	client := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{DirectoryContentType}},
			Body:       io.NopCloser(strings.NewReader(`{"keys":[]}`)),
			Request:    req,
		}, nil
	})}
	verifier := NewVerifier(client)
	fixed := time.Unix(1_765_000_000, 0)
	verifier.now = func() time.Time { return fixed }

	for i := 0; i < 102; i++ {
		agentURL := fmt.Sprintf("https://agent-%d.example%s", i, DirectoryPath)
		if _, err := verifier.directoryKeys(context.Background(), fmt.Sprintf("client-%d", i), agentURL); err != nil {
			t.Fatalf("directoryKeys %d: %v", i, err)
		}
	}
	if got := len(verifier.directories); got > 100 {
		t.Fatalf("cached directories = %d, want at most 100", got)
	}
}

func TestPublicAddressControlRejectsNonPublicDialedAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1:443", "10.1.2.3:443", "172.16.0.10:443", "192.168.1.10:443", "169.254.169.254:443", "[::1]:443", "[fc00::1]:443", "[::ffff:127.0.0.1]:443", "0.0.0.0:443", "[::]:443"} {
		if err := publicAddressControl("tcp", address, nil); err == nil {
			t.Errorf("publicAddressControl(%s) succeeded, want refusal", address)
		}
	}
	if err := publicAddressControl("tcp", "8.8.8.8:443", nil); err != nil {
		t.Fatalf("publicAddressControl(public address): %v", err)
	}
}

func TestSignatureAgentAcceptsCurrentAndLegacyForms(t *testing.T) {
	agent := "https://agent.example"
	want := agent + DirectoryPath
	for header, member := range map[string]string{
		`sig1="` + agent + DirectoryPath + `"`: "sig1",
		`sig1="` + agent + `"`:                 "sig1",
		`"` + agent + DirectoryPath + `"`:      "",
	} {
		got, err := signatureAgentURL(header, member)
		if err != nil || got != want {
			t.Errorf("signatureAgentURL(%q, %q) = %q, %v; want %q", header, member, got, err, want)
		}
	}
	for _, header := range []string{agent + DirectoryPath, `sig1=` + agent + DirectoryPath} {
		if got, err := signatureAgentURL(header, "sig1"); err == nil {
			t.Errorf("unquoted Signature-Agent %q = %q, want rejection", header, got)
		}
	}
}

func TestSignatureAgentUsesOnlyTheCoveredMember(t *testing.T) {
	header := `evil="https://evil.example", sig1="https://agent.example"`
	if got, err := signatureAgentURL(header, "sig1"); err != nil || got != "https://agent.example"+DirectoryPath {
		t.Fatalf("covered member sig1 = %q, %v; want the agent.example directory", got, err)
	}
	if got, err := signatureAgentURL(header, ""); err == nil {
		t.Fatalf("whole-header coverage of two members = %q, want rejection", got)
	}
	if got, err := signatureAgentURL(`sig1="https://evil.example", sig1="https://agent.example"`, "sig1"); err == nil {
		t.Fatalf("repeated member = %q, want rejection", got)
	}
}

func TestVerifierFetchesOnlyTheCoveredAgentDirectory(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
	req.Header.Set("Signature-Agent", `evil="https://evil.example", `+req.Header.Get("Signature-Agent"))

	var fetched []string
	client := directoryClient(server)
	inner := client.Transport
	client.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		fetched = append(fetched, r.URL.Host)
		if r.URL.Host != strings.TrimPrefix(server.URL, "https://") {
			return nil, errors.New("unexpected directory host")
		}
		return inner.RoundTrip(r)
	})
	verifier := NewVerifier(client)
	verifier.now = func() time.Time { return created.Add(time.Minute) }

	if err := verifier.VerifyRequest(context.Background(), req); err != nil {
		t.Fatalf("VerifyRequest: %v (fetched %v)", err, fetched)
	}
	if len(fetched) != 1 || fetched[0] == "evil.example" {
		t.Fatalf("fetched directories %v, want only the covered agent's", fetched)
	}
}

func TestVerifierRemembersFailedDirectories(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }

	for range 3 {
		req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
		if err := verifier.VerifyRequest(context.Background(), req); err == nil {
			t.Fatal("VerifyRequest succeeded against a failing directory")
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("failing directory fetched %d times, want once", got)
	}
}

func TestVerifierDoesNotQueueDirectoryFetches(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }
	for range maxDirectoryFetches {
		verifier.fetchSlots <- struct{}{}
	}

	req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
	if err := verifier.VerifyRequest(context.Background(), req); !errors.Is(err, errDirectoryBusy) {
		t.Fatalf("VerifyRequest with every fetch slot taken = %v, want errDirectoryBusy", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("directory fetched %d times while at capacity, want 0", got)
	}
}

func TestFailedDirectoryStaysSuppressedWhenTheFailureCacheIsFull(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	now := start
	verifier := NewVerifier(nil)
	verifier.now = func() time.Time { return now }
	for i := range maxDirectories {
		verifier.recordFailure(fmt.Sprintf("agent%d.example", i))
		now = now.Add(time.Second)
	}
	verifier.recordFailure("new.example")

	if len(verifier.failures) != maxDirectories {
		t.Fatalf("failure cache holds %d entries, want %d", len(verifier.failures), maxDirectories)
	}
	if _, ok := verifier.failures["agent0.example"]; ok {
		t.Fatal("the oldest failure was kept, want it evicted")
	}
	if _, err := verifier.directoryKeys(context.Background(), "client", "https://agent99.example"+DirectoryPath); err == nil || errors.Is(err, errDirectoryBusy) {
		t.Fatalf("recent failure after a full cache = %v, want it still suppressed", err)
	}
}

func TestPublicAddressControlRejectsSharedReservedAndTranslationRanges(t *testing.T) {
	for _, address := range []string{
		"100.100.100.200:443",
		"100.64.0.1:443",
		"198.18.0.1:443",
		"192.0.0.1:443",
		"240.0.0.1:443",
		"0.1.2.3:443",
		"[64:ff9b::a00:1]:443",
		"[64:ff9b:1::a00:1]:443",
		"[2002:a00:1::1]:443",
		"[2001:0:a00:1::1]:443",
		"[2001:db8::1]:443",
		"192.88.99.1:443",
		"192.31.196.1:443",
		"192.52.193.1:443",
		"192.175.48.1:443",
		"[2001:20::1]:443",
		"[2620:4f:8000::1]:443",
		"[5f00::1]:443",
		"[4000::1]:443",
		"[::ffff:10.0.0.1]:443",
		"[::ffff:100.64.0.1]:443",
	} {
		if err := publicAddressControl("tcp", address, nil); err == nil {
			t.Errorf("publicAddressControl(%s) succeeded, want refusal", address)
		}
	}
	for _, address := range []string{"100.128.0.1:443", "198.20.0.1:443", "[2606:4700::1111]:443"} {
		if err := publicAddressControl("tcp", address, nil); err != nil {
			t.Errorf("publicAddressControl(%s): %v, want allowed", address, err)
		}
	}
}

func TestFetchDirectoryKeepsFewKeysAndTheFirstPerKid(t *testing.T) {
	var keys []directoryJWK
	for i := 0; i < 200; i++ {
		seed := testSeed()
		seed[0], seed[1] = byte(i), byte(i>>8)
		key, err := ParseKey(base64.StdEncoding.EncodeToString(seed))
		if err != nil {
			t.Fatal(err)
		}
		kid := "same"
		if i%2 == 1 {
			kid = fmt.Sprintf("kid-%d", i)
		}
		keys = append(keys, directoryJWK{Kty: "OKP", Crv: "Ed25519", X: key.x, Kid: kid})
	}
	body, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	verifier := NewVerifier(&http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Request: req}, nil
	})})

	got, err := verifier.fetchDirectory(context.Background(), "https://agent.example"+DirectoryPath)
	if err != nil {
		t.Fatalf("fetchDirectory: %v", err)
	}
	if len(got) > maxDirectoryKeys {
		t.Fatalf("kept %d keys, want at most %d", len(got), maxDirectoryKeys)
	}
	seen := map[string]bool{}
	for _, key := range got {
		if seen[key.Kid] {
			t.Fatalf("kid %q kept twice", key.Kid)
		}
		seen[key.Kid] = true
	}
	if len(got) == 0 || got[0].Kid != "same" || got[0].X != keys[0].X {
		t.Fatalf("first kept key = %+v, want the first key in the directory", got)
	}
}

func TestVerifySignatureChecksOnlyOneKeyPerKid(t *testing.T) {
	key := testKey(t)
	created := time.Now().Add(-time.Minute)
	req := signedBotRequest(t, key, "https://agent.example"+DirectoryPath, "https://public.example/page", created)
	inputs, err := parseSignatureInput(req.Header.Get("Signature-Input"))
	if err != nil || len(inputs) != 1 {
		t.Fatalf("parse Signature-Input: %v", err)
	}
	signatures, err := parseSignatureHeader(req.Header.Get("Signature"))
	if err != nil {
		t.Fatalf("parse Signature: %v", err)
	}
	otherSeed := testSeed()
	otherSeed[0] ^= 0xff
	other, err := ParseKey(base64.StdEncoding.EncodeToString(otherSeed))
	if err != nil {
		t.Fatal(err)
	}
	keys := []directoryJWK{
		{Kty: "OKP", Crv: "Ed25519", X: other.x, Kid: key.kid},
		{Kty: "OKP", Crv: "Ed25519", X: key.x, Kid: key.kid},
	}
	if verifySignature(req, inputs[0], signatures[inputs[0].label], keys) {
		t.Fatal("signature verified against a second key with the same kid")
	}
	if !verifySignature(req, inputs[0], signatures[inputs[0].label], keys[1:]) {
		t.Fatal("signature did not verify against its own key")
	}
}

func TestSignatureWindowIsAtMostFiveMinutes(t *testing.T) {
	now := time.Unix(1735689601, 0)
	for _, tc := range []struct {
		expires int64
		want    bool
	}{
		{1735689600 + 300, true},
		{1735689600 + 301, false},
		{4889289600, false},
	} {
		header := fmt.Sprintf(`sig1=("@authority");created=1735689600;expires=%d;keyid="k";alg="ed25519";tag="web-bot-auth"`, tc.expires)
		inputs, err := parseSignatureInput(header)
		if err != nil || len(inputs) != 1 {
			t.Fatalf("parse %q: %v", header, err)
		}
		if got := validSignatureMetadata(inputs[0], now); got != tc.want {
			t.Errorf("expires=%d: validSignatureMetadata = %v, want %v", tc.expires, got, tc.want)
		}
	}
}

func TestSignatureWindowRejectsOverflowingTimestamps(t *testing.T) {
	now := time.Unix(1735689601, 0)
	header := `sig1=("@authority");created=-999999999999999;expires=999999999999999;keyid="k";alg="ed25519";tag="web-bot-auth"`
	inputs, err := parseSignatureInput(header)
	if err != nil || len(inputs) != 1 {
		t.Fatalf("parse %q: %v", header, err)
	}
	if validSignatureMetadata(inputs[0], now) {
		t.Error("a window spanning negative created was accepted")
	}
	header = `sig1=("@authority");created=-9223372036854775000;expires=9223372036854775000;keyid="k";alg="ed25519";tag="web-bot-auth"`
	if inputs, err = parseSignatureInput(header); err == nil && len(inputs) == 1 && validSignatureMetadata(inputs[0], now) {
		t.Error("an overflowing expires-created window was accepted")
	}
}

func TestDictionaryMemberValueKeepsMemberParameters(t *testing.T) {
	for header, want := range map[string]string{
		`sig1="https://agent.example";type=directory`:    `"https://agent.example";type=directory`,
		`a=1, sig1="https://agent.example";x;y="z", b=2`: `"https://agent.example";x;y="z"`,
		`sig1="https://agent.example";flag=?0`:           `"https://agent.example";flag=?0`,
		`sig1="https://agent.example"`:                   `"https://agent.example"`,
	} {
		got, err := dictionaryMemberValue(header, "sig1")
		if err != nil || got != want {
			t.Errorf("dictionaryMemberValue(%q) = %q, %v; want %q", header, got, err, want)
		}
	}
}

func TestVerifierLogsSuccessOncePerHostPerHour(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }
	for i := 0; i < 3; i++ {
		req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
		if err := verifier.VerifyRequest(context.Background(), req); err != nil {
			t.Fatalf("VerifyRequest %d: %v", i, err)
		}
	}
	if got := strings.Count(logs.String(), "verified web bot signature"); got != 1 {
		t.Fatalf("success log lines = %d, want 1:\n%s", got, logs.String())
	}
}

func countingDirectoryClient(hits *atomic.Int32, status int) *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"keys":[]}`)), Request: req}, nil
	})}
}

func TestDirectoryCachesAreKeyedByAgentHost(t *testing.T) {
	var hits atomic.Int32
	verifier := NewVerifier(countingDirectoryClient(&hits, http.StatusOK))
	verifier.now = func() time.Time { return time.Unix(1_765_000_000, 0) }
	if _, err := verifier.directoryKeys(context.Background(), "client", "https://agent.example"+DirectoryPath); err != nil {
		t.Fatalf("first directory: %v", err)
	}
	for i := range 3 {
		if _, err := verifier.directoryKeys(context.Background(), fmt.Sprintf("client-%d", i), fmt.Sprintf("https://agent.example/rotated/%d", i)); err == nil {
			t.Fatalf("rotated path %d on a cached host succeeded, want refusal", i)
		}
	}
	if got := hits.Load(); got != 1 || len(verifier.directories) != 1 {
		t.Fatalf("fetches = %d, cached directories = %d; want 1 and 1", got, len(verifier.directories))
	}

	hits.Store(0)
	failing := NewVerifier(countingDirectoryClient(&hits, http.StatusInternalServerError))
	failing.now = verifier.now
	for i := range 3 {
		if _, err := failing.directoryKeys(context.Background(), fmt.Sprintf("client-%d", i), fmt.Sprintf("https://down.example/%d", i)); err == nil {
			t.Fatalf("failing directory %d succeeded", i)
		}
	}
	if got := hits.Load(); got != 1 || len(failing.failures) != 1 {
		t.Fatalf("fetches = %d, failure entries = %d; want 1 and 1", got, len(failing.failures))
	}
}

func TestClientDirectoryFetchBudget(t *testing.T) {
	var hits atomic.Int32
	now := time.Unix(1_765_000_000, 0)
	verifier := NewVerifier(countingDirectoryClient(&hits, http.StatusOK))
	verifier.now = func() time.Time { return now }
	agent := 0
	fetch := func(client string) error {
		agent++
		_, err := verifier.directoryKeys(context.Background(), client, fmt.Sprintf("https://agent%d.example%s", agent, DirectoryPath))
		return err
	}
	for i := range clientFetchBudget {
		if err := fetch("198.51.100.7"); err != nil {
			t.Fatalf("fetch %d within budget: %v", i, err)
		}
	}
	if err := fetch("198.51.100.7"); !errors.Is(err, errClientOverBudget) {
		t.Fatalf("fetch over budget = %v, want errClientOverBudget", err)
	}
	if got := hits.Load(); got != clientFetchBudget {
		t.Fatalf("directory fetches = %d, want %d", got, clientFetchBudget)
	}
	if err := fetch("203.0.113.9"); err != nil {
		t.Fatalf("another client's fetch: %v", err)
	}
	now = now.Add(clientFetchWindow)
	if err := fetch("198.51.100.7"); err != nil {
		t.Fatalf("fetch after the window: %v", err)
	}
}

func TestVerifyRequestBudgetsByRemoteAddress(t *testing.T) {
	key := testKey(t)
	var hits atomic.Int32
	server := tlsDirectoryServer(t, key, &hits)
	created := time.Now().Add(-time.Minute).Truncate(time.Second)
	verifier := NewVerifier(directoryClient(server))
	verifier.now = func() time.Time { return created.Add(time.Minute) }
	verifier.clients["198.51.100.7"] = clientFetches{windowStart: created, count: clientFetchBudget}

	req := signedBotRequest(t, key, server.URL+DirectoryPath, "https://public.example/page", created)
	req.RemoteAddr = "198.51.100.7:4711"
	if err := verifier.VerifyRequest(context.Background(), req); !errors.Is(err, errClientOverBudget) {
		t.Fatalf("VerifyRequest from a spent client = %v, want errClientOverBudget", err)
	}
	req.RemoteAddr = "203.0.113.9:4711"
	if err := verifier.VerifyRequest(context.Background(), req); err != nil {
		t.Fatalf("VerifyRequest from a fresh client: %v", err)
	}
}

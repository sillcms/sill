package sitecache

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gofiber/fiber/v3"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gocms/api/internal/botauth"
)

func frontDoorBotSeed() []byte {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(0x40 + i)
	}
	return seed
}

func frontDoorBotKey(t *testing.T) *botauth.Key {
	t.Helper()
	key, err := botauth.ParseKey(base64.StdEncoding.EncodeToString(frontDoorBotSeed()))
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	return key
}

func TestBotAuthKeyDirectory(t *testing.T) {
	key := frontDoorBotKey(t)
	var renders atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		http.NotFound(w, r)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, BotAuthKey: key})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	status, header, body := request(t, app, http.MethodGet, botauth.DirectoryPath, nil)
	if status != http.StatusOK {
		t.Fatalf("directory status = %d body %q", status, body)
	}
	if got := header.Get("Content-Type"); got != botauth.DirectoryContentType {
		t.Fatalf("directory Content-Type = %q, want %q", got, botauth.DirectoryContentType)
	}
	if got := header.Get("Cache-Control"); got != "public, max-age=86400" {
		t.Fatalf("directory Cache-Control = %q", got)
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
	if len(directory.Keys) != 1 || directory.Keys[0].Kty != "OKP" || directory.Keys[0].Crv != "Ed25519" || directory.Keys[0].Kid != key.KeyID() || directory.Keys[0].X == "" {
		t.Fatalf("directory keys = %+v", directory.Keys)
	}
	if strings.Contains(string(body), base64.StdEncoding.EncodeToString(frontDoorBotSeed())) {
		t.Fatal("directory response contains private seed material")
	}
	status, header, body = request(t, app, http.MethodHead, botauth.DirectoryPath, nil)
	if status != http.StatusOK || len(body) != 0 || header.Get("Content-Type") != botauth.DirectoryContentType {
		t.Fatalf("HEAD directory = %d body %q type %q", status, body, header.Get("Content-Type"))
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls = %d, want the front door to answer directly", got)
	}
}

func TestBotAuthKeyDirectoryIs404WithoutKeyAndWorksInStaticMode(t *testing.T) {
	var renders atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		http.NotFound(w, r)
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	status, _, _ := request(t, app, http.MethodGet, botauth.DirectoryPath, nil)
	if status != http.StatusNotFound {
		t.Fatalf("directory without key = %d, want 404", status)
	}
	if got := renders.Load(); got != 0 {
		t.Fatalf("renderer calls without key = %d, want 0", got)
	}

	outputDir, _ := staticSite(t, staticFixtureFiles())
	staticApp, err := NewApp(Config{
		Origin:     server.URL,
		Cache:      NewMemoryStore(1 << 20),
		Timeout:    time.Second,
		StaticDir:  outputDir,
		BotAuthKey: frontDoorBotKey(t),
	})
	if err != nil {
		t.Fatalf("static NewApp: %v", err)
	}
	status, header, body := request(t, staticApp, http.MethodGet, botauth.DirectoryPath, nil)
	if status != http.StatusOK || header.Get("Content-Type") != botauth.DirectoryContentType || !strings.Contains(string(body), `"keys"`) {
		t.Fatalf("static directory = %d type %q body %q", status, header.Get("Content-Type"), body)
	}
}

func TestBrowserGPTBotAndClaudeBotGetSameFrontDoorResponse(t *testing.T) {
	var renders atomic.Int64
	app, _ := newTestDoor(t, htmlOrigin(&renders, "entry:bots"), nil, nil)
	agents := []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/537.36 Chrome/120 Safari/537.36",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; GPTBot/1.2; +https://openai.com/gptbot)",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ClaudeBot/1.0; +https://www.anthropic.com/claude-bot)",
	}
	var wantStatus int
	var wantBody, wantCacheControl string
	for i, agent := range agents {
		status, header, body := request(t, app, http.MethodGet, "/bot-page/", map[string]string{"User-Agent": agent})
		if i == 0 {
			wantStatus, wantBody, wantCacheControl = status, string(body), header.Get("Cache-Control")
			continue
		}
		if status != wantStatus || string(body) != wantBody || header.Get("Cache-Control") != wantCacheControl {
			t.Fatalf("%s response = %d %q %q, want %d %q %q", agent, status, body, header.Get("Cache-Control"), wantStatus, wantBody, wantCacheControl)
		}
	}
	if got := renders.Load(); got != 1 {
		t.Fatalf("renders = %d, want all user agents to share the cached page", got)
	}
}

func TestIncomingBotDirectoryFetchFailureDoesNotChangeResponse(t *testing.T) {
	key := frontDoorBotKey(t)
	agentDirectory := httptest.NewTLSServer(http.NotFoundHandler())
	agentOrigin := agentDirectory.URL
	agentClient := agentDirectory.Client()
	agentDirectory.Close()

	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("public page"))
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, BotVerifier: botauth.NewVerifier(agentClient)})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	signer, err := botauth.NewSigner(key, agentOrigin)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	botRequest, err := http.NewRequest(http.MethodGet, "http://example.com/unreachable-agent/", nil)
	if err != nil {
		t.Fatal(err)
	}
	signer.SignRequest(botRequest)
	headers := map[string]string{
		"Signature-Agent": botRequest.Header.Get("Signature-Agent"),
		"Signature-Input": botRequest.Header.Get("Signature-Input"),
		"Signature":       botRequest.Header.Get("Signature"),
	}

	unsignedStatus, unsignedHeader, unsignedBody := request(t, app, http.MethodGet, "/unreachable-agent/", nil)
	signedStatus, signedHeader, signedBody := request(t, app, http.MethodGet, "/unreachable-agent/", headers)
	if signedStatus != unsignedStatus || string(signedBody) != string(unsignedBody) || signedHeader.Get("Cache-Control") != unsignedHeader.Get("Cache-Control") {
		t.Fatalf("signed response after directory failure = %d %q %q, want unchanged %d %q %q", signedStatus, signedBody, signedHeader.Get("Cache-Control"), unsignedStatus, unsignedBody, unsignedHeader.Get("Cache-Control"))
	}
}

func TestIncomingBotSignatureIsCheckedWithoutChangingResponse(t *testing.T) {
	key := frontDoorBotKey(t)
	directoryBody, err := key.DirectoryJSON()
	if err != nil {
		t.Fatalf("DirectoryJSON: %v", err)
	}
	var directoryHits atomic.Int32
	agentDirectory := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directoryHits.Add(1)
		w.Header().Set("Content-Type", botauth.DirectoryContentType)
		_, _ = w.Write(directoryBody)
	}))
	t.Cleanup(agentDirectory.Close)

	var renders atomic.Int64
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		renders.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("same public page"))
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)
	verifier := botauth.NewVerifier(agentDirectory.Client())
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, BotVerifier: verifier})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	signer, err := botauth.NewSigner(key, agentDirectory.URL)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	botRequest, err := http.NewRequest(http.MethodGet, "http://example.com/signed/", nil)
	if err != nil {
		t.Fatal(err)
	}
	signer.SignRequest(botRequest)
	headers := map[string]string{
		"Signature-Agent": botRequest.Header.Get("Signature-Agent"),
		"Signature-Input": botRequest.Header.Get("Signature-Input"),
		"Signature":       botRequest.Header.Get("Signature"),
	}

	unsignedStatus, unsignedHeader, unsignedBody := request(t, app, http.MethodGet, "/signed/", nil)
	signedStatus, signedHeader, signedBody := request(t, app, http.MethodGet, "/signed/", headers)
	if signedStatus != unsignedStatus || string(signedBody) != string(unsignedBody) || signedHeader.Get("Cache-Control") != unsignedHeader.Get("Cache-Control") {
		t.Fatalf("signed response = %d %q %q, want unsigned %d %q %q", signedStatus, signedBody, signedHeader.Get("Cache-Control"), unsignedStatus, unsignedBody, unsignedHeader.Get("Cache-Control"))
	}
	if got := directoryHits.Load(); got != 1 {
		t.Fatalf("agent directory fetches = %d, want 1", got)
	}

	badHeaders := map[string]string{
		"Signature-Agent": headers["Signature-Agent"],
		"Signature-Input": headers["Signature-Input"],
		"Signature":       headers["Signature"][:len(headers["Signature"])-3] + "A" + headers["Signature"][len(headers["Signature"])-2:],
	}
	badStatus, badHeader, badBody := request(t, app, http.MethodGet, "/signed/", badHeaders)
	if badStatus != unsignedStatus || string(badBody) != string(unsignedBody) || badHeader.Get("Cache-Control") != unsignedHeader.Get("Cache-Control") {
		t.Fatalf("bad signed response = %d %q %q, want unchanged %d %q %q", badStatus, badBody, badHeader.Get("Cache-Control"), unsignedStatus, unsignedBody, unsignedHeader.Get("Cache-Control"))
	}
}

type agentDirectoryTransport struct {
	body  []byte
	hosts chan string
}

func (tr *agentDirectoryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tr.hosts <- r.URL.Host
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{botauth.DirectoryContentType}},
		Body:       io.NopCloser(bytes.NewReader(tr.body)),
		Request:    r,
	}, nil
}

func TestIncomingBotFetchBudgetIsPerForwardedClient(t *testing.T) {
	key := frontDoorBotKey(t)
	directoryBody, err := key.DirectoryJSON()
	if err != nil {
		t.Fatalf("DirectoryJSON: %v", err)
	}
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("public page"))
	})
	server := httptest.NewServer(origin)
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name           string
		trustedProxies []string
		secondFetches  bool
	}{
		// app.Test connects from 0.0.0.0, which plays the proxy here.
		{name: "trusted proxy", trustedProxies: []string{"0.0.0.0/32"}, secondFetches: true},
		{name: "untrusted peer", secondFetches: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &agentDirectoryTransport{body: directoryBody, hosts: make(chan string, 64)}
			verifier := botauth.NewVerifier(&http.Client{Transport: transport})
			app, err := NewApp(Config{
				Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second,
				BotVerifier: verifier, TrustedProxies: tc.trustedProxies,
			})
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			agent := 0
			fetched := func(clientIP string) bool {
				t.Helper()
				agent++
				signer, err := botauth.NewSigner(key, fmt.Sprintf("https://agent%d.example", agent))
				if err != nil {
					t.Fatalf("NewSigner: %v", err)
				}
				botRequest, err := http.NewRequest(http.MethodGet, "http://example.com/budget/", nil)
				if err != nil {
					t.Fatal(err)
				}
				signer.SignRequest(botRequest)
				request(t, app, http.MethodGet, "/budget/", map[string]string{
					"X-Forwarded-For": clientIP,
					"Signature-Agent": botRequest.Header.Get("Signature-Agent"),
					"Signature-Input": botRequest.Header.Get("Signature-Input"),
					"Signature":       botRequest.Header.Get("Signature"),
				})
				select {
				case <-transport.hosts:
					return true
				default:
					return false
				}
			}

			for i := range 5 {
				if !fetched("198.51.100.7") {
					t.Fatalf("first client's fetch %d was refused", i+1)
				}
			}
			if fetched("198.51.100.7") {
				t.Fatal("first client fetched past its budget")
			}
			if got := fetched("198.51.100.8"); got != tc.secondFetches {
				t.Fatalf("second forwarded client fetched = %v, want %v", got, tc.secondFetches)
			}
			if !tc.secondFetches {
				return
			}
			// One IPv6 client holds a whole /64, so its addresses share a budget.
			for i := range 5 {
				if !fetched(fmt.Sprintf("2001:db8:0:1::%d", i+1)) {
					t.Fatalf("IPv6 client's fetch %d was refused", i+1)
				}
			}
			if fetched("2001:db8:0:1::99") {
				t.Fatal("another address of the same /64 fetched past the budget")
			}
			if !fetched("2001:db8:0:2::1") {
				t.Fatal("a client in another /64 was refused")
			}
		})
	}
}

type botSeenRecorder struct {
	mu    sync.Mutex
	bots  []botauth.Bot
	kinds []string
}

func (r *botSeenRecorder) Record(bot botauth.Bot, treatment string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bots, r.kinds = append(r.bots, bot), append(r.kinds, treatment)
}

func TestVerifiedBotIsRecordedAndUnsignedRequestsAreNot(t *testing.T) {
	key := frontDoorBotKey(t)
	directoryBody, err := key.DirectoryJSON()
	if err != nil {
		t.Fatalf("DirectoryJSON: %v", err)
	}
	agentDirectory := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", botauth.DirectoryContentType)
		_, _ = w.Write(directoryBody)
	}))
	t.Cleanup(agentDirectory.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("page"))
	}))
	t.Cleanup(server.Close)
	seen := &botSeenRecorder{}
	app, err := NewApp(Config{Origin: server.URL, Cache: NewMemoryStore(1 << 20), Timeout: time.Second, BotVerifier: botauth.NewVerifier(agentDirectory.Client()), BotSeen: seen})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	signer, err := botauth.NewSigner(key, agentDirectory.URL)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	botRequest, err := http.NewRequest(http.MethodGet, "http://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	signer.SignRequest(botRequest)
	headers := map[string]string{
		"Signature-Agent": botRequest.Header.Get("Signature-Agent"),
		"Signature-Input": botRequest.Header.Get("Signature-Input"),
		"Signature":       botRequest.Header.Get("Signature"),
	}

	for range 10 {
		request(t, app, http.MethodGet, "/", nil)
	}
	if len(seen.bots) != 0 {
		t.Fatalf("unsigned requests recorded %+v", seen.bots)
	}
	badSignature := headers["Signature"][:len(headers["Signature"])-3] + "A" + headers["Signature"][len(headers["Signature"])-2:]
	request(t, app, http.MethodGet, "/", map[string]string{"Signature-Agent": headers["Signature-Agent"], "Signature-Input": headers["Signature-Input"], "Signature": badSignature})
	if len(seen.bots) != 0 {
		t.Fatalf("bad signature recorded %+v", seen.bots)
	}

	if status, _, _ := request(t, app, http.MethodGet, "/", headers); status != http.StatusOK {
		t.Fatalf("signed status = %d", status)
	}
	wantHost := strings.TrimPrefix(agentDirectory.URL, "https://")
	if len(seen.bots) != 1 || seen.bots[0].KeyID != key.KeyID() || seen.bots[0].Agent != wantHost || seen.kinds[0] != botauth.TreatmentServed {
		t.Fatalf("recorded %+v %v, want key %q agent %q served", seen.bots, seen.kinds, key.KeyID(), wantHost)
	}
}

func TestBotTreatmentRecordsANonHTTPErrorAsError(t *testing.T) {
	app := fiber.New()
	var got string
	app.Use(func(c fiber.Ctx) error {
		err := c.Next()
		got = botTreatment(c, err)
		return nil
	})
	app.Get("/boom", func(fiber.Ctx) error { return errors.New("boom") })
	app.Get("/limited", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTooManyRequests) })
	for path, want := range map[string]string{"/boom": botauth.TreatmentError, "/limited": botauth.TreatmentRateLimited} {
		if _, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil)); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s treatment = %q, want %q", path, got, want)
		}
	}
}

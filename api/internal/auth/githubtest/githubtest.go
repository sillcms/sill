// Package githubtest runs a fake GitHub OAuth server for tests.
package githubtest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// GitHub is a fake GitHub OAuth server. It checks the PKCE exchange and answers
// the user endpoint with the account Issue registered for the code.
type GitHub struct {
	t   *testing.T
	srv *httptest.Server
	// ClientID is the client the token exchange accepts.
	ClientID string

	mu                  sync.Mutex
	codes               map[string]issued
	tokens              map[string]issued
	tokenError          bool
	tokenErrorWithToken bool
	tokenCalls          int
	userCalls           int
	lastTokenID         string
}

type issued struct {
	challenge string
	id        any
	login     string
}

// Endpoints are the three addresses auth.GitHubEndpoints takes in a test.
type Endpoints struct {
	AuthorizeURL string
	TokenURL     string
	UserURL      string
}

func New(t *testing.T) *GitHub {
	t.Helper()
	g := &GitHub{t: t, ClientID: "github-test-client", codes: map[string]issued{}, tokens: map[string]issued{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.tokenCalls++
		errorAnswer := g.tokenError
		errorWithToken := g.tokenErrorWithToken
		g.mu.Unlock()
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if errorAnswer {
			answer := map[string]any{"error": "bad_verification_code", "error_description": "The code passed is incorrect or expired."}
			if errorWithToken {
				answer["access_token"] = "github-access-token-for-tests"
			}
			writeJSON(w, http.StatusOK, answer)
			return
		}
		g.mu.Lock()
		c, ok := g.codes[r.PostForm.Get("code")]
		delete(g.codes, r.PostForm.Get("code"))
		g.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || r.PostForm.Get("client_id") != g.ClientID || r.PostForm.Get("client_secret") == "" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			writeJSON(w, http.StatusOK, map[string]any{"error": "bad_verification_code"})
			return
		}
		g.mu.Lock()
		g.lastTokenID = "github-access-token-for-tests"
		g.tokens["github-access-token-for-tests"] = c
		g.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"access_token": "github-access-token-for-tests", "token_type": "bearer"})
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.userCalls++
		g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer github-access-token-for-tests" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "bad credentials"})
			return
		}
		g.mu.Lock()
		account := g.tokens["github-access-token-for-tests"]
		g.mu.Unlock()
		answer := map[string]any{"login": account.login}
		if account.id != nil {
			answer["id"] = account.id
		}
		writeJSON(w, http.StatusOK, answer)
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// URLs is the test replacement for GitHub's fixed addresses.
func (g *GitHub) URLs() Endpoints {
	return Endpoints{
		AuthorizeURL: g.srv.URL + "/login/oauth/authorize",
		TokenURL:     g.srv.URL + "/login/oauth/access_token",
		UserURL:      g.srv.URL + "/user",
	}
}

// Issue registers the account code exchanges for. The authorize URL must carry
// the parameters GitHub sign-in is specified to use; id may be any JSON value
// so a test can register a malformed one, and a nil id leaves the field out.
func (g *GitHub) Issue(authURL, code string, id any, login string) {
	g.t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		g.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("allow_signup") != "false" ||
		q.Get("client_id") != g.ClientID || q.Has("scope") || q.Has("nonce") {
		g.t.Fatalf("authorize URL query = %s, want S256 PKCE, allow_signup=false, the client and no scope or nonce", q.Encode())
	}
	g.mu.Lock()
	g.codes[code] = issued{challenge: q.Get("code_challenge"), id: id, login: login}
	g.mu.Unlock()
}

// AnswerTokenWithError makes the token endpoint answer status 200 with an
// error object, as GitHub does for a refused exchange.
func (g *GitHub) AnswerTokenWithError() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokenError = true
}

// AnswerTokenWithErrorAndToken makes the token endpoint answer status 200
// with an error object that also carries the test access token.
func (g *GitHub) AnswerTokenWithErrorAndToken() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokenError = true
	g.tokenErrorWithToken = true
}

// Counts reports token and user endpoint calls.
func (g *GitHub) Counts() (token, user int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tokenCalls, g.userCalls
}

// TokenLeak reports whether the test access token appears in text.
func TokenLeak(text string) bool {
	return strings.Contains(text, "github-access-token-for-tests")
}

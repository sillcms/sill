package httpapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"gocms/api/internal/auth"
	"gocms/api/internal/idempotency"
)

func idempotentRequest(t *testing.T, app *fiber.App, key, body string) (int, []byte, http.Header) {
	t.Helper()
	return keyedPost(t, app, "/api/v1/admin/entries", key, body)
}

func keyedPost(t *testing.T, app *fiber.App, path, key, body string) (int, []byte, http.Header) {
	t.Helper()
	return keyedPostAs(t, app, path, adminToken, key, body)
}

func keyedPostAs(t *testing.T, app *fiber.App, path, token, key, body string) (int, []byte, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(idempotency.Header, key)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST %s with idempotency key: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw, resp.Header
}

type keyedResult struct {
	status int
	body   []byte
	err    error
}

func keyedPostAsync(app *fiber.App, path, key, body string) <-chan keyedResult {
	out := make(chan keyedResult, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+adminToken)
		req.Header.Set(idempotency.Header, key)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second})
		if err != nil {
			out <- keyedResult{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		out <- keyedResult{status: resp.StatusCode, body: raw, err: err}
	}()
	return out
}

func awaitKeyedResult(t *testing.T, ch <-chan keyedResult) keyedResult {
	t.Helper()
	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("keyed request: %v", got.err)
		}
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for keyed request")
		return keyedResult{}
	}
}

func TestIdempotencyKeyReplaysAdminCreate(t *testing.T) {
	app, pool := newApp(t)
	body := `{"type":"post","slug":"idempotent-create","lang":"en","title":"Idempotent create"}`

	status, first, _ := idempotentRequest(t, app, "create-entry-1", body)
	if status != http.StatusCreated {
		t.Fatalf("first create status = %d body %s, want 201", status, first)
	}
	status, second, _ := idempotentRequest(t, app, "create-entry-1", body)
	if status != http.StatusCreated {
		t.Fatalf("replayed create status = %d body %s, want 201", status, second)
	}
	if string(second) != string(first) {
		t.Fatalf("replayed body = %s, want stored response %s", second, first)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = 'idempotent-create'`).Scan(&rows); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if rows != 1 {
		t.Fatalf("entries with slug = %d, want 1", rows)
	}
}

func TestIdempotencyKeyDoesNotReplayAcrossCredentials(t *testing.T) {
	_, pool := newApp(t)
	app := fiber.New()
	app.Post("/created", auth.Middleware(auth.NewStore(pool)), idempotency.Middleware(idempotency.NewStore(pool), nil), func(c fiber.Ctx) error {
		return c.Status(fiber.StatusCreated).SendString("created")
	})

	body := `{"x":1}`
	status, first, _ := keyedPost(t, app, "/created", "same-user-different-credential", body)
	if status != http.StatusCreated {
		t.Fatalf("first create status = %d body %s, want 201", status, first)
	}
	var userID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT user_id FROM api_tokens WHERE name = 'test' ORDER BY created_at DESC LIMIT 1`).Scan(&userID); err != nil {
		t.Fatalf("find token user: %v", err)
	}
	scoped := issue(t, auth.NewStore(pool), userID, auth.NewToken{Name: "redirect manager", Scopes: []string{string(auth.CapRedirectsManage)}})

	status, repeat, _ := keyedPostAs(t, app, "/created", scoped, "same-user-different-credential", body)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("repeat with another credential status = %d body %s, want 422", status, repeat)
	}
}

// An agent can refresh its token between two tries, so the stored answer belongs
// to the grant and not to the token that asked first.
func TestIdempotencyKeyBelongsToTheSessionOrGrant(t *testing.T) {
	admin, pool := newApp(t)
	store := auth.NewStore(pool)
	app := fiber.New()
	calls := 0
	app.Post("/created", auth.Middleware(store), idempotency.Middleware(idempotency.NewStore(pool), nil), func(c fiber.Ctx) error {
		calls++
		return c.Status(fiber.StatusCreated).SendString(fmt.Sprintf("created %d", calls))
	})
	const email = "retry@example.test"
	personWithPassword(t, pool, email)
	user := &auth.User{Role: auth.RoleEditor}
	if err := pool.QueryRow(t.Context(), `SELECT id FROM users WHERE email = $1`, email).Scan(&user.ID); err != nil {
		t.Fatal(err)
	}
	session := func() func(*http.Request) {
		t.Helper()
		cookie := sessionCookie(t, login(t, admin, email, sessionPassword))
		return func(req *http.Request) {
			req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
			req.Header.Set(auth.CSRFHeader, "1")
		}
	}
	bearer := func(token string) func(*http.Request) {
		return func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+token) }
	}
	grant := previewOAuthGrant(t, pool, user.ID, user.Role, auth.CapEntriesRead)
	refreshed, err := store.RotateRefreshToken(t.Context(), grant.refreshToken, grant.clientID)
	if err != nil {
		t.Fatal(err)
	}
	otherGrant := previewOAuthGrant(t, pool, user.ID, user.Role, auth.CapEntriesRead)
	firstSession := session()
	apiToken := bearer(issue(t, store, user.ID, auth.NewToken{Name: "same user"}))

	post := func(key string, sign func(*http.Request)) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/created", strings.NewReader(`{"x":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(idempotency.Header, key)
		sign(req)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	for _, tc := range []struct {
		name         string
		first, retry func(*http.Request)
		others       map[string]func(*http.Request)
	}{
		{"session", firstSession, firstSession, map[string]func(*http.Request){
			"another session": session(), "a grant": bearer(refreshed.AccessToken), "an API token": apiToken,
		}},
		{"grant", bearer(grant.accessToken), bearer(refreshed.AccessToken), map[string]func(*http.Request){
			"another grant": bearer(otherGrant.accessToken), "a session": firstSession, "an API token": apiToken,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, first := post(tc.name, tc.first)
			if status != http.StatusCreated {
				t.Fatalf("first request = %d %s, want 201", status, first)
			}
			if status, body := post(tc.name, tc.retry); status != http.StatusCreated || body != first {
				t.Errorf("retry = %d %s, want the stored 201 %s", status, body, first)
			}
			for name, other := range tc.others {
				if status, body := post(tc.name, other); status != http.StatusUnprocessableEntity {
					t.Errorf("%s of the same user = %d %s, want 422", name, status, body)
				}
			}
		})
	}
}

func TestIdempotencyReplaysLocationButNotRateLimitHeaders(t *testing.T) {
	_, pool := newApp(t)
	app := fiber.New()
	const location = "/api/v1/admin/entries/created-id"
	app.Post("/created", auth.Middleware(auth.NewStore(pool)), idempotency.Middleware(idempotency.NewStore(pool), nil), func(c fiber.Ctx) error {
		c.Set(fiber.HeaderLocation, location)
		c.Set("RateLimit-Limit", "10")
		return c.Status(fiber.StatusCreated).SendString("created")
	})

	status, _, firstHeaders := keyedPost(t, app, "/created", "header-replay", `{"x":1}`)
	if status != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201", status)
	}
	if firstHeaders.Get(fiber.HeaderLocation) != location || firstHeaders.Get("RateLimit-Limit") != "10" {
		t.Fatalf("first response headers Location=%q RateLimit-Limit=%q, want test headers", firstHeaders.Get(fiber.HeaderLocation), firstHeaders.Get("RateLimit-Limit"))
	}

	status, _, replayHeaders := keyedPost(t, app, "/created", "header-replay", `{"x":1}`)
	if status != http.StatusCreated {
		t.Fatalf("replayed create status = %d, want 201", status)
	}
	if got := replayHeaders.Get(fiber.HeaderLocation); got != location {
		t.Fatalf("replayed Location = %q, want %q", got, location)
	}
	if got := replayHeaders.Get("RateLimit-Limit"); got != "" {
		t.Fatalf("replayed RateLimit-Limit = %q, want the time-specific header omitted", got)
	}
}

func TestIdempotencyKeyWithDifferentBodyIs422(t *testing.T) {
	app, _ := newApp(t)
	firstBody := `{"type":"post","slug":"idempotent-first","lang":"en","title":"First"}`
	status, body, _ := idempotentRequest(t, app, "create-entry-2", firstBody)
	if status != http.StatusCreated {
		t.Fatalf("first create status = %d body %s, want 201", status, body)
	}

	changed := `{"type":"post","slug":"idempotent-changed","lang":"en","title":"Changed"}`
	status, body, _ = idempotentRequest(t, app, "create-entry-2", changed)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("changed body status = %d body %s, want 422", status, body)
	}
	if !strings.Contains(string(body), "different request body") {
		t.Fatalf("changed body response = %s, want the idempotency error", body)
	}
}

func TestCreateWithoutIdempotencyKeyKeepsExistingConflict(t *testing.T) {
	app, _ := newApp(t)
	body := `{"type":"post","slug":"not-idempotent","lang":"en","title":"Not idempotent"}`
	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body); status != http.StatusCreated {
		t.Fatalf("first create status = %d body %s, want 201", status, body)
	}
	status, raw := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body)
	if status != http.StatusConflict {
		t.Fatalf("second create without a key status = %d body %s, want 409", status, raw)
	}
}

func TestIdempotencyCleanupRemovesExpiredKeys(t *testing.T) {
	app, pool := newApp(t)
	body := `{"type":"post","slug":"expired-key","lang":"en","title":"Expired key"}`
	status, responseBody, _ := idempotentRequest(t, app, "expired-key", body)
	if status != http.StatusCreated {
		t.Fatalf("create status = %d body %s, want 201", status, responseBody)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE idempotency_keys SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatalf("expire key: %v", err)
	}
	if err := idempotency.NewCleanupWorker(pool).Work(t.Context(), &river.Job[idempotency.CleanupArgs]{}); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM idempotency_keys`).Scan(&rows); err != nil {
		t.Fatalf("count keys: %v", err)
	}
	if rows != 0 {
		t.Fatalf("expired keys left = %d, want 0", rows)
	}
}

func TestTokenCreateIdempotencyStoresNoPlaintext(t *testing.T) {
	app, pool := newApp(t)
	body := `{"name":"idempotent token"}`
	status, first, _ := keyedPost(t, app, "/api/v1/admin/tokens", "token-create-key", body)
	if status != http.StatusCreated {
		t.Fatalf("token create status = %d body %s, want 201", status, first)
	}
	var created struct {
		Data struct {
			Plaintext string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(first, &created); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if created.Data.Plaintext == "" {
		t.Fatalf("token response carries no plaintext token: %s", first)
	}

	var stored []byte
	if err := pool.QueryRow(t.Context(), `SELECT response_body FROM idempotency_keys WHERE key = 'token-create-key'`).Scan(&stored); err != nil {
		t.Fatalf("read stored idempotent response: %v", err)
	}
	if bytes.Contains(stored, []byte(created.Data.Plaintext)) {
		t.Fatal("idempotency row stores the plaintext API token")
	}

	status, replay, _ := keyedPost(t, app, "/api/v1/admin/tokens", "token-create-key", body)
	if status != http.StatusConflict {
		t.Fatalf("secret replay status = %d body %s, want 409", status, replay)
	}
	if !strings.Contains(string(replay), "one-time secret") {
		t.Fatalf("secret replay response = %s, want a clear one-time secret problem", replay)
	}
}

func TestIdempotencyLeaseExpiryLetsRetryTakeOver(t *testing.T) {
	app, pool := newApp(t)
	body := `{"type":"post","slug":"lease-takeover","lang":"en","title":"Lease takeover"}`
	bodyHash := sha256.Sum256([]byte(body))
	var userID, tokenID uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT user_id, id FROM api_tokens WHERE name = 'test' ORDER BY created_at DESC LIMIT 1`).Scan(&userID, &tokenID); err != nil {
		t.Fatalf("find token user: %v", err)
	}
	material := append(bodyHash[:], 0)
	material = append(material, []byte("token:"+tokenID.String())...)
	bodyHash = sha256.Sum256(material)
	if _, err := pool.Exec(t.Context(), `INSERT INTO idempotency_keys (user_id, method, path, key, body_hash, lease_token, locked_until)
		VALUES ($1, 'POST', '/api/v1/admin/entries', 'expired-lease', $2, $3, now() - interval '1 second')`, userID, bodyHash[:], uuid.New()); err != nil {
		t.Fatalf("insert expired in-progress key: %v", err)
	}

	status, responseBody, _ := idempotentRequest(t, app, "expired-lease", body)
	if status != http.StatusCreated {
		t.Fatalf("retry after lease expiry status = %d body %s, want 201", status, responseBody)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM entries WHERE slug = 'lease-takeover'`).Scan(&rows); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if rows != 1 {
		t.Fatalf("entries with slug = %d, want 1", rows)
	}
}

func TestIdempotencyPanicReleasesKey(t *testing.T) {
	_, pool := newApp(t)
	panicApp := fiber.New()
	panicApp.Use(func(c fiber.Ctx) (err error) {
		defer func() {
			if recover() != nil {
				err = c.SendStatus(fiber.StatusInternalServerError)
			}
		}()
		return c.Next()
	})
	calls := 0
	panicApp.Post("/panic", auth.Middleware(auth.NewStore(pool)), idempotency.Middleware(idempotency.NewStore(pool), nil), func(c fiber.Ctx) error {
		calls++
		if calls == 1 {
			panic("test panic")
		}
		return c.Status(fiber.StatusCreated).SendString("created")
	})

	status, body, _ := keyedPost(t, panicApp, "/panic", "panic-key", `{"x":1}`)
	if status != http.StatusInternalServerError {
		t.Fatalf("panic status = %d body %s, want 500", status, body)
	}
	status, body, _ = keyedPost(t, panicApp, "/panic", "panic-key", `{"x":1}`)
	if status != http.StatusCreated {
		t.Fatalf("retry after panic status = %d body %s, want 201", status, body)
	}
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}

func TestIdempotencyLeaseFenceKeepsRetryResponse(t *testing.T) {
	_, pool := newApp(t)
	app := fiber.New()
	var calls atomic.Int32
	aStarted := make(chan struct{})
	bStarted := make(chan struct{})
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	var releaseAOnce, releaseBOnce sync.Once
	finishA := func() { releaseAOnce.Do(func() { close(releaseA) }) }
	finishB := func() { releaseBOnce.Do(func() { close(releaseB) }) }
	t.Cleanup(finishA)
	t.Cleanup(finishB)

	app.Post("/slow", auth.Middleware(auth.NewStore(pool)), idempotency.Middleware(idempotency.NewStore(pool), nil), func(c fiber.Ctx) error {
		switch calls.Add(1) {
		case 1:
			close(aStarted)
			<-releaseA
			return c.Status(fiber.StatusCreated).SendString("response A")
		case 2:
			close(bStarted)
			<-releaseB
			return c.Status(fiber.StatusCreated).SendString("response B")
		default:
			return fiber.NewError(fiber.StatusInternalServerError, "unexpected handler call")
		}
	})
	body := `{"n":1}`
	var logBuf bytes.Buffer
	defaultLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(defaultLogger) })

	a := keyedPostAsync(app, "/slow", "lease-fence", body)
	select {
	case <-aStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("request A did not start")
	}
	if _, err := pool.Exec(t.Context(), `UPDATE idempotency_keys SET locked_until = now() - interval '1 second' WHERE key = 'lease-fence'`); err != nil {
		t.Fatalf("expire request A lease: %v", err)
	}

	b := keyedPostAsync(app, "/slow", "lease-fence", body)
	select {
	case <-bStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("request B did not take over the expired lease")
	}
	finishB()
	gotB := awaitKeyedResult(t, b)
	if gotB.status != http.StatusCreated || string(gotB.body) != "response B" {
		t.Fatalf("request B = %d %s, want 201 response B", gotB.status, gotB.body)
	}

	finishA()
	gotA := awaitKeyedResult(t, a)
	if gotA.status != http.StatusCreated || string(gotA.body) != "response A" {
		t.Fatalf("request A = %d %s, want 201 response A", gotA.status, gotA.body)
	}

	gotC := awaitKeyedResult(t, keyedPostAsync(app, "/slow", "lease-fence", body))
	if gotC.status != http.StatusCreated || string(gotC.body) != "response B" {
		t.Fatalf("request C = %d %s, want B's stored 201 response", gotC.status, gotC.body)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("handler calls = %d, want 2", got)
	}
	if got := strings.Count(logBuf.String(), "idempotency.lease_lost"); got != 1 {
		t.Fatalf("lost-lease log count = %d, want 1; logs:\n%s", got, logBuf.String())
	}

	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM idempotency_keys WHERE key = 'lease-fence'`).Scan(&rows); err != nil {
		t.Fatalf("count stored responses: %v", err)
	}
	var stored []byte
	if err := pool.QueryRow(t.Context(), `SELECT response_body FROM idempotency_keys WHERE key = 'lease-fence'`).Scan(&stored); err != nil {
		t.Fatalf("read stored response: %v", err)
	}
	if rows != 1 || string(stored) != "response B" {
		t.Fatalf("stored responses = %d %q, want one response B", rows, stored)
	}
}

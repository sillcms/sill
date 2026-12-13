package deploy_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

func staticJob(reason string) *river.Job[deploy.StaticDeployArgs] {
	return &river.Job[deploy.StaticDeployArgs]{Args: deploy.StaticDeployArgs{Reason: reason}}
}

func onlyDeploy(t *testing.T, pool *pgxpool.Pool) (status, detail string) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `SELECT status, detail FROM deploys ORDER BY id DESC LIMIT 1`).Scan(&status, &detail); err != nil {
		t.Fatalf("read deploy: %v", err)
	}
	return status, detail
}

func deployCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM deploys`).Scan(&n); err != nil {
		t.Fatalf("count deploys: %v", err)
	}
	return n
}

func TestWorkerPostsSignedHook(t *testing.T) {
	pool := testdb.Open(t)
	secret := "test-hook-secret"

	var gotBody []byte
	var gotSignature, gotContentType, gotMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotContentType = r.Header.Get("Content-Type")
		gotSignature = r.Header.Get("X-CMS-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	worker := newHookWorker(pool, deploy.Settings{HookURL: server.URL, HookSecret: secret, Debounce: time.Second})
	if err := worker.Work(t.Context(), staticJob("manual")); err != nil {
		t.Fatalf("Work: %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Fatalf("hook method = %q, want POST", gotMethod)
	}
	if gotContentType != "application/json" {
		t.Fatalf("hook content type = %q", gotContentType)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotBody)
	wantSignature := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSignature != wantSignature {
		t.Fatalf("signature = %q, want %q", gotSignature, wantSignature)
	}

	var payload struct {
		Event     string `json:"event"`
		Reason    string `json:"reason"`
		ChangedAt string `json:"changed_at"`
	}
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("hook body is not JSON: %v", err)
	}
	if payload.Event != "site.content_changed" || payload.Reason != "manual" {
		t.Fatalf("hook payload = %#v", payload)
	}
	if _, err := time.Parse(time.RFC3339Nano, payload.ChangedAt); err != nil {
		t.Fatalf("changed_at %q does not parse: %v", payload.ChangedAt, err)
	}

	if n := deployCount(t, pool); n != 1 {
		t.Fatalf("deploy count = %d, want 1", n)
	}
	status, detail := onlyDeploy(t, pool)
	if status != "succeeded" || detail != "" {
		t.Fatalf("deploy status/detail = %q/%q, want succeeded/empty", status, detail)
	}
}

func TestWorkerNon2xxRecordsFailedDeploy(t *testing.T) {
	pool := testdb.Open(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer server.Close()

	worker := newHookWorker(pool, deploy.Settings{HookURL: server.URL, Debounce: time.Second})
	err := worker.Work(t.Context(), staticJob("content_changed"))
	if err == nil || !strings.Contains(err.Error(), "deploy hook returned 500") {
		t.Fatalf("Work error = %v, want deploy hook returned 500", err)
	}

	if n := deployCount(t, pool); n != 1 {
		t.Fatalf("deploy count = %d, want 1", n)
	}
	status, detail := onlyDeploy(t, pool)
	if status != "failed" {
		t.Fatalf("deploy status = %q, want failed", status)
	}
	if detail != deploy.ReasonHookFailed {
		t.Fatalf("deploy detail = %q, want %q", detail, deploy.ReasonHookFailed)
	}
}

func TestWorkerHookErrorDoesNotStoreHookURL(t *testing.T) {
	pool := testdb.Open(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	hookURL := server.URL + "/secret-hook-path?token=secret-token"
	server.Close()

	worker := newHookWorker(pool, deploy.Settings{HookURL: hookURL, Debounce: time.Second})
	err := worker.Work(t.Context(), staticJob("content_changed"))
	if err == nil {
		t.Fatal("Work error = nil, want hook error")
	}

	status, detail := onlyDeploy(t, pool)
	if status != "failed" {
		t.Fatalf("deploy status = %q, want failed", status)
	}
	if strings.Contains(detail, hookURL) || strings.Contains(detail, "secret-hook-path") || strings.Contains(detail, "secret-token") {
		t.Fatalf("deploy detail leaks hook URL: %q", detail)
	}
}

func TestWorkerMalformedHookErrorDoesNotStoreHookURL(t *testing.T) {
	pool := testdb.Open(t)
	hookURL := "http://example.com/%zz/secret-hook-path?token=secret-token"

	worker := newHookWorker(pool, deploy.Settings{HookURL: hookURL, Debounce: time.Second})
	err := worker.Work(t.Context(), staticJob("content_changed"))
	if err == nil {
		t.Fatal("Work error = nil, want hook error")
	}

	status, detail := onlyDeploy(t, pool)
	if status != "failed" {
		t.Fatalf("deploy status = %q, want failed", status)
	}
	if strings.Contains(detail, hookURL) || strings.Contains(detail, "secret-hook-path") || strings.Contains(detail, "secret-token") {
		t.Fatalf("deploy detail leaks hook URL: %q", detail)
	}
}

// newHookWorker is a worker whose only publisher is the signed webhook.
func newHookWorker(pool *pgxpool.Pool, s deploy.Settings) *deploy.Worker {
	return deploy.NewWorker(pool, s, deploy.NewWebhookPublisher(s))
}

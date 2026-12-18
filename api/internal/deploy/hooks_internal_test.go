package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/db"
	"gocms/api/internal/logging"
)

// openHookTestDB mirrors the small part of testdb.Open this package can use
// without an import cycle: testdb's notifier helper itself imports deploy.
func openHookTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}
	if _, err := pool.Exec(ctx, `TRUNCATE deploys, deploy_hook_settings, river_job RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate deploy tables: %v", err)
	}
	return pool
}

func TestMaskHookURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://api.netlify.com/build_hooks/abc1234":  "https://api.netlify.com/build_hooks/••••1234",
		"https://api.netlify.com/build_hooks/abc1234/": "https://api.netlify.com/build_hooks/••••1234",
		"http://localhost:9999/hook?token=secret":      "http://localhost:9999/••••",
		"https://example.test/build/abc%2Fdef1234":     "https://example.test/build/••••1234",
		"https://user:pass@example.test/x/y/z":         "https://example.test/x/y/••••",
		"https://example.test":                         "https://example.test/••••",
	} {
		got := maskHookURL(raw)
		if got != want {
			t.Errorf("maskHookURL(%q) = %q, want %q", raw, got, want)
		}
		if len(raw) > 4 && got == raw {
			t.Errorf("maskHookURL(%q) returned the full URL", raw)
		}
	}
}

func TestPostDeployHookMalformedRedirectOmitsHookURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+r.Host+r.URL.RequestURI()+"#%zz")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()
	target := server.URL + "/synthetic-hook-secret?token=synthetic-query-secret"
	client := server.Client()
	client.Timeout = 5 * time.Second
	_, err := postDeployHook(t.Context(), client, logging.Secret(target), "", nil, []byte("{}"))
	if err == nil {
		t.Fatal("malformed redirect returned no error")
	}
	for _, fragment := range []string{target, "synthetic-hook-secret", "synthetic-query-secret"} {
		if strings.Contains(err.Error(), fragment) {
			t.Fatal("hook request error exposes its credential-bearing URL")
		}
	}
}

func TestHookPublishRespectsSettings(t *testing.T) {
	pool := openHookTestDB(t)
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	configs := []HookConfig{{Name: "netlify", URL: "http://localhost:49998/hook"}, {Name: "backup", URL: "http://localhost:49999/hook"}}
	store := NewHookStore(pool, jobs, configs)
	off := false
	if _, err := store.Update(ctx, "netlify", HookInput{Enabled: &off}); err != nil {
		t.Fatalf("disable netlify: %v", err)
	}
	manual := HookRunsManual
	if _, err := store.Update(ctx, "backup", HookInput{Runs: &manual}); err != nil {
		t.Fatalf("make backup manual: %v", err)
	}
	event := PublishEvent{Reason: "content_changed", Tags: []string{"entry:1"}, ChangedAt: time.Now()}
	if err := store.Publish(ctx, event); err != nil {
		t.Fatalf("Publish with hooks off or manual: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deploys WHERE kind = 'hook'`).Scan(&rows); err != nil {
		t.Fatalf("count hook rows: %v", err)
	}
	if rows != 0 {
		t.Fatalf("hook rows with hooks off or manual = %d, want 0", rows)
	}

	on := true
	if _, err := store.Update(ctx, "netlify", HookInput{Enabled: &on}); err != nil {
		t.Fatalf("enable netlify: %v", err)
	}
	if err := store.Publish(ctx, event); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if err := store.Publish(ctx, event); err != nil {
		t.Fatalf("second Publish: %v", err)
	}
	var names []string
	rowsOut, err := pool.Query(ctx, `SELECT hook_name FROM deploys WHERE kind = 'hook' ORDER BY id`)
	if err != nil {
		t.Fatalf("read hook rows: %v", err)
	}
	defer rowsOut.Close()
	for rowsOut.Next() {
		var name string
		if err := rowsOut.Scan(&name); err != nil {
			t.Fatalf("scan hook row: %v", err)
		}
		names = append(names, name)
	}
	if len(names) != 2 || names[0] != "netlify" || names[1] != "netlify" {
		t.Fatalf("hook rows after two publishes = %#v, want netlify twice", names)
	}
	var jobsCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'deploy_hook'`).Scan(&jobsCount); err != nil {
		t.Fatalf("count hook jobs: %v", err)
	}
	if jobsCount != 2 {
		t.Fatalf("hook jobs = %d, want 2", jobsCount)
	}
}

func TestHookRunsRecordActorAndSummary(t *testing.T) {
	pool := openHookTestDB(t)
	ctx := t.Context()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	store := NewHookStore(pool, jobs, []HookConfig{{Name: "backup", URL: "http://localhost:49999/hook"}})
	actor := createEditor(t, pool, "Hook Editor")

	if err := store.Publish(ctx, PublishEvent{
		Reason: "publish", Tags: []string{"entry:1"}, ChangedAt: time.Now(),
		ActorID: &actor.ID, Summary: "Published Home",
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if err := store.Run(ctx, "backup", &actor.ID); err != nil {
		t.Fatalf("Run: %v", err)
	}

	runs, err := ListRuns(ctx, pool, 10, 0)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	got := map[string]Run{}
	for _, r := range runs {
		if r.Kind == KindHook {
			got[r.Summary] = r
		}
	}
	for _, summary := range []string{"Published Home", "Ran the backup deploy hook"} {
		r, ok := got[summary]
		if !ok || r.Actor == nil || r.Actor.ID != actor.ID || r.Actor.Name != "Hook Editor" {
			t.Fatalf("hook run %q = %+v (found %v), want credited to the editor", summary, r, ok)
		}
	}
}

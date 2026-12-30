package deploy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

type riverJobInserter interface {
	Insert(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

type scriptedSiteZipJobs struct {
	inner             riverJobInserter
	pool              *pgxpool.Pool
	store             *deploy.SiteZipStore
	finishImmediately bool
	workErr           error
}

func (j *scriptedSiteZipJobs) Insert(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	res, err := j.inner.Insert(ctx, args, opts)
	if err != nil || res.UniqueSkippedAsDuplicate || !j.finishImmediately {
		return res, err
	}
	siteArgs, ok := args.(deploy.SiteZipArgs)
	if !ok {
		return nil, fmt.Errorf("job args = %T, want deploy.SiteZipArgs", args)
	}
	worker := deploy.NewSiteZipWorker(j.store)
	j.workErr = worker.Work(ctx, &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args:   siteArgs,
	})
	if j.workErr != nil {
		return res, nil
	}
	if err := completeSiteZipJob(ctx, j.pool, siteArgs.Token); err != nil {
		return nil, err
	}
	return res, nil
}

func completeSiteZipJob(ctx context.Context, pool *pgxpool.Pool, token string) error {
	tag, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now()
		WHERE kind = 'site_zip' AND args->>'token' = $1`, token)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("completed %d site ZIP jobs, want 1", tag.RowsAffected())
	}
	return nil
}

func writeSiteZipServiceBuild(t *testing.T, webDir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(webDir, "build.sh"), []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func newScriptedSiteZipStore(t *testing.T, webDir, outputDir string) (*pgxpool.Pool, *scriptedSiteZipJobs, *deploy.SiteZipStore) {
	t.Helper()
	pool := testdb.Open(t)
	riverJobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	jobs := &scriptedSiteZipJobs{inner: riverJobs, pool: pool, finishImmediately: true}
	publisher := &deploy.StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := deploy.NewSiteZipStore(pool, jobs, publisher, "https://site.example")
	jobs.store = store
	return pool, jobs, store
}

func siteZipStateBody(t *testing.T, state map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func writeSiteZipState(t *testing.T, outputDir string, state map[string]any) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(outputDir, ".site-zip.json"), siteZipStateBody(t, state), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runSiteZipJob(t *testing.T, pool *pgxpool.Pool, store *deploy.SiteZipStore) string {
	t.Helper()
	var token string
	if err := pool.QueryRow(t.Context(), `SELECT args->>'token' FROM river_job WHERE kind = 'site_zip' ORDER BY id DESC`).Scan(&token); err != nil {
		t.Fatalf("read site ZIP job token: %v", err)
	}
	worker := deploy.NewSiteZipWorker(store)
	if err := worker.Work(t.Context(), &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args:   deploy.SiteZipArgs{Token: token},
	}); err != nil {
		t.Fatalf("site ZIP worker: %v", err)
	}
	if err := completeSiteZipJob(t.Context(), pool, token); err != nil {
		t.Fatal(err)
	}
	return token
}

func TestSiteZipInterruptedStateDoesNotLoseAFastWorkerOutcome(t *testing.T) {
	tests := []struct {
		name       string
		build      string
		wantStatus string
		wantReason string
	}{
		{"success", `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`, "ready", ""},
		{"failure", `mkdir -p "$ASTRO_OUT_DIR"
printf partial > "$ASTRO_OUT_DIR/index.html"
exit 7
`, "failed", "The site build failed."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			webDir := t.TempDir()
			outputDir := t.TempDir()
			writeSiteZipServiceBuild(t, webDir, tc.build)
			_, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
			createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			if err := os.WriteFile(filepath.Join(outputDir, ".site-zip-previous.zip"), []byte("old!"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeSiteZipState(t, outputDir, map[string]any{
				"token": "interrupted", "file": ".site-zip-previous.zip", "status": "running", "site_url": "https://site.example",
				"files": 1, "size_bytes": 4, "created_at": createdAt,
				"started_at": createdAt, "pages_done": 1, "pages_total": 3,
			})

			created, err := store.Create(t.Context())
			if err != nil {
				t.Fatalf("create site ZIP: %v", err)
			}
			if jobs.workErr != nil {
				t.Fatalf("fast site ZIP worker: %v", jobs.workErr)
			}
			if created.Status != "running" {
				t.Fatalf("created status = %q, want running", created.Status)
			}
			st, err := store.Status(t.Context())
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			if st.Status != tc.wantStatus || st.FailureReason != tc.wantReason {
				t.Fatalf("status = %q with reason %q, want %q with reason %q", st.Status, st.FailureReason, tc.wantStatus, tc.wantReason)
			}
			if tc.wantStatus == "failed" {
				if st.Files != 1 || st.SizeBytes != 4 || st.CreatedAt == nil || !st.CreatedAt.Equal(createdAt) {
					t.Fatalf("failed status ZIP metadata = files %d, size %d, created %v, want the interrupted run's finished ZIP", st.Files, st.SizeBytes, st.CreatedAt)
				}
			}
		})
	}
}

func openSiteZipStateWriter(t *testing.T, path string) *os.File {
	t.Helper()
	type result struct {
		file *os.File
		err  error
	}
	opened := make(chan result, 1)
	go func() {
		file, err := os.OpenFile(path, os.O_WRONLY, 0)
		opened <- result{file: file, err: err}
	}()
	select {
	case res := <-opened:
		if res.err != nil {
			t.Fatalf("open the state pipe for writing: %v", res.err)
		}
		return res.file
	case <-time.After(5 * time.Second):
		t.Fatal("status never opened the state pipe")
		return nil
	}
}

func TestSiteZipStatusRereadsTheQueueAroundTheState(t *testing.T) {
	pool := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	riverJobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	publisher := &deploy.StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := deploy.NewSiteZipStore(pool, riverJobs, publisher, "https://site.example")
	statePath := filepath.Join(outputDir, ".site-zip.json")
	if err := syscall.Mkfifo(statePath, 0o644); err != nil {
		t.Fatalf("make the state pipe: %v", err)
	}
	type result struct {
		status deploy.SiteZipStatus
		err    error
	}
	answered := make(chan result, 1)
	go func() {
		st, err := store.Status(t.Context())
		answered <- result{status: st, err: err}
	}()

	writer := openSiteZipStateWriter(t, statePath)
	token := "new-run"
	if _, err := riverJobs.Insert(t.Context(), deploy.SiteZipArgs{Token: token}, nil); err != nil {
		t.Fatalf("insert the new run after the first queue read: %v", err)
	}
	started := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	body := siteZipStateBody(t, map[string]any{
		"token": token, "status": "running", "site_url": "https://site.example", "started_at": started,
	})
	if _, err := writer.Write(body); err != nil {
		t.Fatalf("write the running state: %v", err)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatalf("replace the state pipe: %v", err)
	}
	if err := os.WriteFile(statePath, body, 0o644); err != nil {
		t.Fatalf("write the regular state file for the reread: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the state pipe writer: %v", err)
	}

	res := <-answered
	if res.err != nil {
		t.Fatalf("status: %v", res.err)
	}
	if res.status.Status != "running" {
		t.Fatalf("status = %q, want running after a job was inserted between the queue read and the state read", res.status.Status)
	}
	if res.status.StartedAt == nil || !res.status.StartedAt.Equal(started) {
		t.Fatalf("started_at = %v, want the matching run's start", res.status.StartedAt)
	}
}

func TestSiteZipFastFailureDoesNotKeepTheLastRunsProgress(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
printf '12:00:00   ├─ /a/index.html (+1ms) \n'
printf '12:00:00   ├─ /b/index.html (+1ms) \n'
`)
	pool, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
	jobs.finishImmediately = false

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("first create: %v", err)
	}
	runSiteZipJob(t, pool, store)
	first, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("first status: %v", err)
	}
	if first.Status != "ready" || first.StartedAt == nil || first.PagesDone != 2 || first.PagesTotal != 2 {
		t.Fatalf("first status = %#v, want a ready two-page build with a start time", first)
	}

	writeSiteZipServiceBuild(t, webDir, `exit 7
`)
	jobs.finishImmediately = true
	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("replacement create: %v", err)
	}
	if jobs.workErr != nil {
		t.Fatalf("fast replacement worker: %v", jobs.workErr)
	}
	st, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("replacement status: %v", err)
	}
	if st.Status != "failed" {
		t.Fatalf("replacement status = %q, want failed", st.Status)
	}
	if st.StartedAt == nil {
		t.Fatal("replacement failure has no start time, want the replacement's own start")
	}
	if st.StartedAt.Equal(*first.StartedAt) {
		t.Fatalf("replacement failure kept the first run's start time %v", st.StartedAt)
	}
	if st.PagesDone != 0 || st.PagesTotal != 0 {
		t.Fatalf("replacement failure progress = %d/%d, want no page numbers from the first run", st.PagesDone, st.PagesTotal)
	}
}

package deploy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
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

type finishingSiteZipJobs struct {
	store *deploy.SiteZipStore
}

func (j *finishingSiteZipJobs) Insert(ctx context.Context, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	siteArgs, ok := args.(deploy.SiteZipArgs)
	if !ok {
		return nil, fmt.Errorf("job args = %T, want deploy.SiteZipArgs", args)
	}
	worker := deploy.NewSiteZipWorker(j.store)
	err := worker.Work(ctx, &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 3},
		Args:   siteArgs,
	})
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, err
}

func writeSiteZipServiceBuild(t *testing.T, webDir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(webDir, "build.sh"), []byte("#!/bin/sh\nset -eu\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSiteZipWorkerFinishBeforeCreateState(t *testing.T) {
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
			pool := testdb.Open(t)
			webDir := t.TempDir()
			outputDir := t.TempDir()
			writeSiteZipServiceBuild(t, webDir, tc.build)
			jobs := &finishingSiteZipJobs{}
			publisher := &deploy.StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
			store := deploy.NewSiteZipStore(pool, jobs, publisher, "https://site.example")
			jobs.store = store

			created, err := store.Create(t.Context())
			if err != nil {
				t.Fatalf("create site ZIP: %v", err)
			}
			if created.Status != tc.wantStatus {
				t.Fatalf("created status = %q, want %q", created.Status, tc.wantStatus)
			}
			st, err := store.Status(t.Context())
			if err != nil {
				t.Fatalf("status: %v", err)
			}
			if st.Status != tc.wantStatus || st.FailureReason != tc.wantReason {
				t.Fatalf("status = %q with reason %q, want %q with reason %q", st.Status, st.FailureReason, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

func TestSiteZipStatusReadsStateAfterTheQueue(t *testing.T) {
	control := testdb.Open(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`)

	config, err := pgxpool.ParseConfig(control.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	var armed atomic.Bool
	var token string
	var hookErr error
	config.PrepareConn = func(ctx context.Context, _ *pgx.Conn) (bool, error) {
		if token == "" || !armed.CompareAndSwap(true, false) {
			return true, nil
		}
		finished := time.Now().UTC().Format(time.RFC3339Nano)
		zipName := ".site-zip-" + token + ".zip"
		body, err := json.Marshal(map[string]any{
			"token": token, "file": zipName, "status": "ready", "site_url": "https://site.example",
			"files": 1, "size_bytes": 4, "created_at": finished, "finished_at": finished,
		})
		if err == nil {
			err = os.WriteFile(filepath.Join(outputDir, ".site-zip.json"), body, 0o644)
		}
		if err == nil {
			_, err = control.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'site_zip'`)
		}
		hookErr = err
		return true, nil
	}
	hooked, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer hooked.Close()
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(hooked), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	publisher := &deploy.StaticPublisher{Pool: hooked, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := deploy.NewSiteZipStore(hooked, jobs, publisher, "https://site.example")
	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("create site ZIP: %v", err)
	}
	if err := hooked.QueryRow(t.Context(), `SELECT args->>'token' FROM river_job WHERE kind = 'site_zip'`).Scan(&token); err != nil {
		t.Fatal(err)
	}
	zipName := ".site-zip-" + token + ".zip"
	if err := os.WriteFile(filepath.Join(outputDir, zipName), []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, "site.zip"), []byte("good"), 0o644); err != nil {
		t.Fatal(err)
	}

	armed.Store(true)
	st, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if hookErr != nil {
		t.Fatalf("finish between the state read and the queue read: %v", hookErr)
	}
	if st.Status != "ready" {
		t.Fatalf("status = %q, want ready after the worker finished before the queue read", st.Status)
	}
}

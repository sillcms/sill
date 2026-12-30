package deploy_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
	"gocms/api/internal/deploy"
	"gocms/api/internal/testdb"
)

const siteZipStaticBuildLockKey int64 = 29114395429925986

func TestSiteZipWorkerSharesTheStaticBuildLock(t *testing.T) {
	pool := testdb.Open(t)
	ctx := t.Context()
	webDir := t.TempDir()
	outputDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "build.sh"), []byte(`#!/bin/sh
set -eu
mkdir -p "$ASTRO_OUT_DIR"
printf built > "$ASTRO_OUT_DIR/index.html"
printf started > "`+webDir+`/started"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	publisher := &deploy.StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := deploy.NewSiteZipStore(pool, jobs, publisher, "https://site.example")
	if _, err := store.Create(ctx); err != nil {
		t.Fatalf("create site ZIP job: %v", err)
	}
	var id int64
	var token string
	if err := pool.QueryRow(ctx, `SELECT id, args->>'token' FROM river_job WHERE kind = 'site_zip'`).Scan(&id, &token); err != nil {
		t.Fatal(err)
	}

	held, err := db.LockSession(ctx, pool, siteZipStaticBuildLockKey)
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(func() { db.CloseSession(held) })
	defer release()
	done := make(chan error, 1)
	go func() {
		worker := deploy.NewSiteZipWorker(store)
		done <- worker.Work(ctx, &river.Job[deploy.SiteZipArgs]{
			JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3},
			Args:   deploy.SiteZipArgs{Token: token},
		})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for waiting := false; !waiting; time.Sleep(10 * time.Millisecond) {
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND classid::bigint = ($1::bigint >> 32) & 4294967295 AND objid::bigint = $1::bigint & 4294967295
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`, siteZipStaticBuildLockKey).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if !waiting && time.Now().After(deadline) {
			t.Fatal("the site ZIP build never waited for the static build lock")
		}
	}
	if _, err := os.Stat(filepath.Join(webDir, "started")); !os.IsNotExist(err) {
		t.Fatalf("the site ZIP build started while the static build lock was held: %v", err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("site ZIP worker: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outputDir, ".site-zip-"+token+".zip")); err != nil {
		t.Fatalf("token-named ZIP after the lock released: %v", err)
	}
}

package deploy

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

func TestSiteZipOpenRereadsStateWhenTheFileDisappears(t *testing.T) {
	pool := openHookTestDB(t)
	webDir := t.TempDir()
	outputDir := t.TempDir()
	oldName := ".site-zip-old.zip"
	newName := ".site-zip-new.zip"
	if err := os.WriteFile(filepath.Join(outputDir, oldName), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outputDir, newName), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	writeState := func(token, name, contents string) {
		t.Helper()
		body, err := json.Marshal(siteZipState{
			Token: token, File: name,
			SiteZipStatus: SiteZipStatus{Status: "ready", SiteURL: "https://site.example", Files: 1, SizeBytes: int64(len(contents)), CreatedAt: &createdAt},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outputDir, siteZipStateFile), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeState("old-run", oldName, "old")

	publisher := &StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := NewSiteZipStore(pool, nil, publisher, "https://site.example")
	var replace sync.Once
	store.beforeOpenHook = func() {
		replace.Do(func() {
			writeState("new-run", newName, "new")
			if err := os.Remove(filepath.Join(outputDir, oldName)); err != nil {
				t.Errorf("remove the replaced ZIP: %v", err)
			}
		})
	}

	st, file, err := store.Open(t.Context())
	if err != nil {
		t.Fatalf("open after the replacement removed the old file: %v", err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read the replacement ZIP: %v", err)
	}
	if string(body) != "new" {
		t.Fatalf("open read %q, want the replacement file", body)
	}
	if st.Files != 1 || st.SizeBytes != 3 || st.CreatedAt == nil || !st.CreatedAt.Equal(createdAt) {
		t.Fatalf("open status = files %d, size %d, created %v, want the replacement metadata", st.Files, st.SizeBytes, st.CreatedAt)
	}
}

func TestSiteZipStateWriteFailureKeepsTheLastZip(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	pool := openHookTestDB(t)
	ctx := t.Context()
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeBuild := func(body string) {
		t.Helper()
		script := "#!/bin/sh\nset -eu\nmkdir -p \"$ASTRO_OUT_DIR\"\nprintf '" + body + "' > \"$ASTRO_OUT_DIR/index.html\"\n"
		if err := os.WriteFile(filepath.Join(webDir, "build.sh"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	publisher := &StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test"}
	store := NewSiteZipStore(pool, jobs, publisher, "https://site.example")
	run := func() error {
		t.Helper()
		if _, err := store.Create(ctx); err != nil {
			t.Fatalf("create site ZIP job: %v", err)
		}
		var id int64
		var token string
		if err := pool.QueryRow(ctx, `SELECT id, args->>'token' FROM river_job WHERE kind = 'site_zip' ORDER BY id DESC`).Scan(&id, &token); err != nil {
			t.Fatal(err)
		}
		workErr := NewSiteZipWorker(store).Work(ctx, &river.Job[SiteZipArgs]{
			JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3},
			Args:   SiteZipArgs{Token: token},
		})
		if _, err := pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		return workErr
	}
	download := func() string {
		t.Helper()
		_, file, err := store.Open(ctx)
		if err != nil {
			t.Fatalf("open the site ZIP: %v", err)
		}
		defer func() { _ = file.Close() }()
		body, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}

	writeBuild("good")
	if err := run(); err != nil {
		t.Fatalf("first site ZIP worker: %v", err)
	}
	good := download()

	writeBuild("replacement")
	store.beforeFinishWriteHook = func() {
		if err := os.Chmod(outputDir, 0o555); err != nil {
			t.Error(err)
		}
	}
	// t.TempDir cannot remove a read-only directory.
	t.Cleanup(func() { _ = os.Chmod(outputDir, 0o755) })
	if err := run(); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("worker with an unwritable state = %v, want permission denied", err)
	}

	if download() != good {
		t.Fatal("the download changed after the state write failed")
	}
}

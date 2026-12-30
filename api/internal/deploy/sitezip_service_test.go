package deploy_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/deploy"
	"gocms/api/internal/storage"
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
		JobRow: &rivertype.JobRow{ID: res.Job.ID, Attempt: 1, MaxAttempts: 3},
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

func runSiteZipJob(t *testing.T, pool *pgxpool.Pool, store *deploy.SiteZipStore) int64 {
	t.Helper()
	var id int64
	var token string
	var createdAt time.Time
	if err := pool.QueryRow(t.Context(), `SELECT id, args->>'token', created_at FROM river_job WHERE kind = 'site_zip' ORDER BY id DESC`).Scan(&id, &token, &createdAt); err != nil {
		t.Fatalf("read site ZIP job: %v", err)
	}
	worker := deploy.NewSiteZipWorker(store)
	if err := worker.Work(t.Context(), &river.Job[deploy.SiteZipArgs]{
		JobRow: &rivertype.JobRow{ID: id, Attempt: 1, MaxAttempts: 3, CreatedAt: createdAt},
		Args:   deploy.SiteZipArgs{Token: token},
	}); err != nil {
		t.Fatalf("site ZIP worker: %v", err)
	}
	if err := completeSiteZipJob(t.Context(), pool, token); err != nil {
		t.Fatal(err)
	}
	return id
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

func TestSiteZipStatusIgnoresARetainedJobOlderThanTheState(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`)
	pool, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
	jobs.finishImmediately = false

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("discarded create: %v", err)
	}
	var discardedID int64
	if err := pool.QueryRow(t.Context(), `SELECT id FROM river_job WHERE kind = 'site_zip'`).Scan(&discardedID); err != nil {
		t.Fatalf("read discarded job: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'discarded', finalized_at = now() WHERE id = $1`, discardedID); err != nil {
		t.Fatalf("discard the first creation: %v", err)
	}
	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("replacement create: %v", err)
	}
	finishedID := runSiteZipJob(t, pool, store)
	if finishedID <= discardedID {
		t.Fatalf("finished job id = %d, want newer than discarded job id %d", finishedID, discardedID)
	}
	if _, err := pool.Exec(t.Context(), `DELETE FROM river_job WHERE id = $1`, finishedID); err != nil {
		t.Fatalf("remove the finished job as River's cleaner would: %v", err)
	}

	st, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Status != "ready" || st.FailureReason != "" {
		t.Fatalf("status = %q with reason %q, want ready with no failure reason", st.Status, st.FailureReason)
	}
	if st.Files != 1 || st.SizeBytes == 0 || st.CreatedAt == nil {
		t.Fatalf("ready ZIP metadata = files %d, size %d, created %v, want the finished build", st.Files, st.SizeBytes, st.CreatedAt)
	}
}

// A database made new beside an old output folder numbers its jobs from 1 again.
func TestSiteZipStatusAnswersRunningForAQueuedJobNumberedBelowTheFinishedOne(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`)
	pool, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
	jobs.finishImmediately = false

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("first create: %v", err)
	}
	finishedID := runSiteZipJob(t, pool, store)
	if _, err := pool.Exec(t.Context(), `DELETE FROM river_job WHERE id = $1`, finishedID); err != nil {
		t.Fatalf("remove the finished job: %v", err)
	}
	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("second create: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET id = $1 WHERE kind = 'site_zip'`, finishedID-1); err != nil {
		t.Fatalf("number the queued job below the finished one: %v", err)
	}

	st, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Status != "running" {
		t.Fatalf("status with a queued job = %q, want running", st.Status)
	}
}

// The same new database, but the creation ends before the worker can write its state.
func TestSiteZipStatusReportsAFailedJobNumberedBelowTheFinishedOne(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`)
	pool, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
	jobs.finishImmediately = false

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("first create: %v", err)
	}
	finishedID := runSiteZipJob(t, pool, store)
	if _, err := pool.Exec(t.Context(), `DELETE FROM river_job WHERE id = $1`, finishedID); err != nil {
		t.Fatalf("remove the finished job: %v", err)
	}
	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("second create: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE river_job SET id = $1, state = 'discarded', finalized_at = now()
		WHERE kind = 'site_zip'`, finishedID-1); err != nil {
		t.Fatalf("discard the second creation below the finished one: %v", err)
	}

	st, err := store.Status(t.Context())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Status != "failed" || st.FailureReason == "" {
		t.Fatalf("status = %q with reason %q, want the second creation's failure", st.Status, st.FailureReason)
	}
	if st.Files != 1 || st.CreatedAt == nil {
		t.Fatalf("finished ZIP = files %d, created %v, want the first one still offered", st.Files, st.CreatedAt)
	}
}

func TestSiteZipOpenAnswersRunningWhileJobAndStateKeepChanging(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf good > "$ASTRO_OUT_DIR/index.html"
`)
	pool, jobs, store := newScriptedSiteZipStore(t, webDir, outputDir)
	jobs.finishImmediately = false

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("first create: %v", err)
	}
	runSiteZipJob(t, pool, store)
	statePath := filepath.Join(outputDir, ".site-zip.json")
	readyBody, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read the finished state: %v", err)
	}
	var finishedState struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(readyBody, &finishedState); err != nil {
		t.Fatalf("decode the finished state: %v", err)
	}
	wantZip, err := os.ReadFile(filepath.Join(outputDir, finishedState.File))
	if err != nil {
		t.Fatalf("read the finished ZIP: %v", err)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatalf("replace the state file with a pipe: %v", err)
	}
	if err := syscall.Mkfifo(statePath, 0o644); err != nil {
		t.Fatalf("make the first state pipe: %v", err)
	}

	type openResult struct {
		status deploy.SiteZipStatus
		body   []byte
		err    error
	}
	answered := make(chan openResult, 1)
	go func() {
		st, file, err := store.Open(t.Context())
		if err != nil {
			answered <- openResult{status: st, err: err}
			return
		}
		body, readErr := io.ReadAll(file)
		closeErr := file.Close()
		if readErr != nil {
			err = readErr
		} else if closeErr != nil {
			err = closeErr
		}
		answered <- openResult{status: st, body: body, err: err}
	}()

	pipeNumber := 0
	writeRound := func(change func(), replace bool) {
		t.Helper()
		writer := openSiteZipStateWriter(t, statePath)
		change()
		if _, err := writer.Write(readyBody); err != nil {
			t.Fatalf("write the state pipe: %v", err)
		}
		if replace {
			pipeNumber++
			next := filepath.Join(outputDir, fmt.Sprintf(".site-zip-state-pipe-%d", pipeNumber))
			if err := syscall.Mkfifo(next, 0o644); err != nil {
				t.Fatalf("make the next state pipe: %v", err)
			}
			if err := os.Rename(next, statePath); err != nil {
				t.Fatalf("move the next state pipe into place: %v", err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close the state pipe writer: %v", err)
		}
	}
	completeJob := func(id int64) {
		t.Helper()
		tag, err := pool.Exec(t.Context(), `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE id = $1`, id)
		if err != nil {
			t.Fatalf("complete job %d: %v", id, err)
		}
		if tag.RowsAffected() != 1 {
			t.Fatalf("completed %d rows for job %d, want 1", tag.RowsAffected(), id)
		}
	}
	insertJob := func(token string) int64 {
		t.Helper()
		res, err := jobs.inner.Insert(t.Context(), deploy.SiteZipArgs{Token: token}, nil)
		if err != nil {
			t.Fatalf("insert %s: %v", token, err)
		}
		if res.UniqueSkippedAsDuplicate {
			t.Fatalf("insert %s was skipped as a duplicate", token)
		}
		return res.Job.ID
	}

	writeRound(func() {
		completeJob(insertJob("second-run"))
	}, true)
	writeRound(func() {
		completeJob(insertJob("third-run"))
	}, true)
	writeRound(func() {
		completeJob(insertJob("replacement-run"))
	}, false)

	var res openResult
	select {
	case res = <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("open never answered while the job and state kept changing")
	}
	if res.err != nil {
		t.Fatalf("open while the job and state kept changing: %v", res.err)
	}
	if res.status.Status != "running" {
		t.Fatalf("open status = %q, want running while the job and state keep changing", res.status.Status)
	}
	if res.status.Files != 1 || res.status.SizeBytes != int64(len(wantZip)) || res.status.CreatedAt == nil {
		t.Fatalf("running ZIP metadata = files %d, size %d, created %v, want the finished ZIP", res.status.Files, res.status.SizeBytes, res.status.CreatedAt)
	}
	if !bytes.Equal(res.body, wantZip) {
		t.Fatalf("open served %d bytes, want the finished %d-byte ZIP", len(res.body), len(wantZip))
	}
}

func TestSiteZipLeavesOutAPendingUploadAPageNames(t *testing.T) {
	webDir := t.TempDir()
	outputDir := t.TempDir()
	writeSiteZipServiceBuild(t, webDir, `mkdir -p "$ASTRO_OUT_DIR"
printf '<img src="/media/photo.png"><img src="/media/pending/2026/12/unchecked.png">' > "$ASTRO_OUT_DIR/index.html"
`)
	media, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"photo.png", "pending/2026/12/unchecked.png"} {
		if err := media.Put(t.Context(), key, strings.NewReader("bytes"), 5, "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	pool := testdb.Open(t)
	riverJobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	publisher := &deploy.StaticPublisher{Pool: pool, OutputDir: outputDir, WebDir: webDir, BuildCmd: "./build.sh", Timeout: 5 * time.Second, APIURL: "http://api.test", Media: media}
	store := deploy.NewSiteZipStore(pool, &scriptedSiteZipJobs{inner: riverJobs, pool: pool}, publisher, "https://site.example")

	if _, err := store.Create(t.Context()); err != nil {
		t.Fatalf("create: %v", err)
	}
	runSiteZipJob(t, pool, store)
	_, file, err := store.Open(t.Context())
	if err != nil {
		t.Fatalf("open the ZIP: %v", err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range archive.File {
		if !strings.HasSuffix(entry.Name, "/") {
			names = append(names, entry.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"index.html", "media/photo.png"}; !slices.Equal(names, want) {
		t.Fatalf("ZIP files = %q, want %q", names, want)
	}
}

func TestSiteZipCreateQueuesNothingWhenItAnswersWithAnError(t *testing.T) {
	outputDir := t.TempDir()
	pool, jobs, store := newScriptedSiteZipStore(t, t.TempDir(), outputDir)
	jobs.finishImmediately = false
	if err := os.WriteFile(filepath.Join(outputDir, ".site-zip.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(t.Context()); err == nil {
		t.Fatal("Create with an unreadable state succeeded, want its error")
	}
	var queued int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'site_zip'`).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 0 {
		t.Errorf("Create answered with an error and queued %d jobs, want none", queued)
	}
}

package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/content"
	"gocms/api/internal/exports"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/languages"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

func newExportApp(t *testing.T) (*fiber.App, *pgxpool.Pool, storage.Driver) {
	t.Helper()
	driver, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app, pool := newApp(t, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(d.Pool), &river.Config{})
		if err != nil {
			t.Fatalf("river client: %v", err)
		}
		d.Exports = exports.NewStore(d.Pool, jobs, driver)
		d.Languages = languages.NewStore(d.Pool, &testdb.Notifier{})
	})
	return app, pool, driver
}

func runExportJob(t *testing.T, pool *pgxpool.Pool, driver storage.Driver, runID string, attempt int) error {
	t.Helper()
	var args exports.RunArgs
	if err := json.Unmarshal([]byte(`{"run_id":"`+runID+`"}`), &args); err != nil {
		t.Fatal(err)
	}
	w := exports.NewWorker(pool, content.NewStore(pool, &testdb.Notifier{}), driver)
	return w.Work(t.Context(), &river.Job[exports.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: exports.MaxAttempts},
		Args:   args,
	})
}

func createEntryWithStatus(t *testing.T, app *fiber.App, body, status string) {
	t.Helper()
	code, out := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body)
	if code != http.StatusCreated {
		t.Fatalf("create entry status = %d body %s", code, out)
	}
	if status == "draft" {
		return
	}
	id := dataOf[content.Entry](t, out).ID.String()
	if code, out := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+id+"/status", adminToken, `{"status":"`+status+`"}`); code != http.StatusOK {
		t.Fatalf("set status %s = %d body %s", status, code, out)
	}
}

func download(t *testing.T, app *fiber.App, id, token string) (*http.Response, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/exports/"+id+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func TestExportRunLifecycle(t *testing.T) {
	app, pool, driver := newExportApp(t)
	testdb.RemoveLanguages(t, pool, "sv")
	t.Cleanup(func() { testdb.RemoveLanguages(t, pool, "sv") })

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, `{"format":"json"}`)
	if status != http.StatusUnprocessableEntity || !bytes.Contains(body, []byte("nothing to export")) {
		t.Fatalf("empty export status = %d body %s, want 422 nothing to export", status, body)
	}

	if status, body := request(t, app, http.MethodPost, "/api/v1/admin/languages", adminToken, `{"code":"sv","name":"Svenska"}`); status != http.StatusCreated {
		t.Fatalf("add language status = %d body %s", status, body)
	}
	createEntryWithStatus(t, app, `{"type":"post","slug":"one","lang":"en","title":"One"}`, "published")
	createEntryWithStatus(t, app, `{"type":"page","slug":"two","lang":"en","title":"Two"}`, "published")
	createEntryWithStatus(t, app, `{"type":"post","slug":"tre","lang":"sv","title":"Tre"}`, "published")
	createEntryWithStatus(t, app, `{"type":"post","slug":"draft","lang":"en","title":"Draft"}`, "draft")
	createEntryWithStatus(t, app, `{"type":"post","slug":"binned","lang":"en","title":"Binned"}`, "trash")

	for _, tc := range []struct{ body, want string }{
		{`{"format":"wxr"}`, "not available yet"},
		{`{"format":"csv"}`, "format must be json or wxr"},
		{`{"format":"json","types":["product"]}`, "types must be post or page"},
		{`{"format":"json","langs":["xx"]}`, "langs must list known languages"},
		{`{"format":"json","types":["page"],"langs":["sv"]}`, "nothing to export"},
	} {
		status, body := request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, tc.body)
		if status != http.StatusUnprocessableEntity || !bytes.Contains(body, []byte(tc.want)) {
			t.Errorf("POST %s = %d %s, want 422 %q", tc.body, status, body, tc.want)
		}
	}

	editor := roleToken(t, pool, "editor")
	if status, _ := request(t, app, http.MethodPost, "/api/v1/admin/exports", editor, `{"format":"json"}`); status != http.StatusForbidden {
		t.Fatalf("editor create status = %d, want 403", status)
	}

	status, body = request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, `{"format":"json","types":["post"]}`)
	if status != http.StatusAccepted {
		t.Fatalf("create export status = %d body %s, want 202", status, body)
	}
	run := dataOf[exports.Run](t, body)
	if run.Status != "queued" || run.Total != 2 || run.Downloadable {
		t.Fatalf("new run = %+v, want queued with 2 entries", run)
	}
	if run.Counts.Types["post"] != 2 || run.Counts.Languages["en"] != 1 || run.Counts.Languages["sv"] != 1 || len(run.Counts.Types) != 1 {
		t.Fatalf("counts = %+v, want 2 posts, 1 en and 1 sv", run.Counts)
	}
	var queued int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM river_job WHERE kind = 'content_export' AND args->>'run_id' = $1`, run.ID.String()).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued jobs for run = %d (%v), want 1", queued, err)
	}

	if resp, body := download(t, app, run.ID.String(), adminToken); resp.StatusCode != http.StatusConflict {
		t.Fatalf("download before the job ran = %d %s, want 409", resp.StatusCode, body)
	}
	if err := runExportJob(t, pool, driver, run.ID.String(), 1); err != nil {
		t.Fatalf("run export job: %v", err)
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/exports/"+run.ID.String(), adminToken, "")
	if status != http.StatusOK {
		t.Fatalf("get run status = %d body %s", status, body)
	}
	done := dataOf[exports.Run](t, body)
	if done.Status != "succeeded" || done.Progress != 2 || !done.Downloadable || done.ExpiresAt == nil || done.SizeBytes == 0 || done.Error != "" {
		t.Fatalf("finished run = %+v", done)
	}

	if resp, _ := download(t, app, run.ID.String(), editor); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("editor download = %d, want 403", resp.StatusCode)
	}
	resp, file := download(t, app, run.ID.String(), adminToken)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("download = %d %v", resp.StatusCode, resp.Header)
	}
	var slugs []string
	lines := bufio.NewScanner(bytes.NewReader(file))
	for lines.Scan() {
		var e content.Entry
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatalf("export line %q: %v", lines.Text(), err)
		}
		slugs = append(slugs, e.Slug)
	}
	slices.Sort(slugs)
	if !slices.Equal(slugs, []string{"one", "tre"}) {
		t.Fatalf("exported slugs = %v, want published posts one and tre", slugs)
	}

	// A repeated job leaves a finished run and its file alone.
	createEntryWithStatus(t, app, `{"type":"post","slug":"later","lang":"en","title":"Later"}`, "published")
	if err := runExportJob(t, pool, driver, run.ID.String(), 2); err != nil {
		t.Fatalf("rerun export job: %v", err)
	}
	if _, again := download(t, app, run.ID.String(), adminToken); !bytes.Equal(again, file) {
		t.Fatal("rerunning a finished export changed its file")
	}

	status, body = request(t, app, http.MethodGet, "/api/v1/admin/exports?limit=1", adminToken, "")
	if list := dataOf[[]exports.Run](t, body); status != http.StatusOK || len(list) != 1 || list[0].ID != run.ID {
		t.Fatalf("list = %d %s", status, body)
	}

	if _, err := pool.Exec(t.Context(), `UPDATE export_runs SET expires_at = now() - interval '1 minute' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if resp, body := download(t, app, run.ID.String(), adminToken); resp.StatusCode != http.StatusGone {
		t.Fatalf("expired download = %d %s, want 410", resp.StatusCode, body)
	}
	if err := exports.NewCleanupWorker(pool, driver).Work(t.Context(), nil); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := driver.Open(t.Context(), "exports/"+run.ID.String()+".jsonl"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expired file open err = %v, want not found", err)
	}
}

type failingDriver struct{ storage.Driver }

func (failingDriver) Put(context.Context, string, io.Reader, int64, string) error {
	return errors.New("disk on fire at /secret/path")
}

func TestExportRunRecordsFailureAfterLastAttempt(t *testing.T) {
	app, pool, driver := newExportApp(t)
	createEntryWithStatus(t, app, `{"type":"post","slug":"one","lang":"en","title":"One"}`, "draft")

	status, body := request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, `{"format":"json","include_drafts":true}`)
	if status != http.StatusAccepted {
		t.Fatalf("create export status = %d body %s", status, body)
	}
	id := dataOf[exports.Run](t, body).ID.String()

	broken := failingDriver{driver}
	for _, tc := range []struct {
		attempt    int
		wantStatus string
	}{{1, "queued"}, {exports.MaxAttempts, "failed"}} {
		attempt, wantStatus := tc.attempt, tc.wantStatus
		if err := runExportJob(t, pool, broken, id, attempt); err == nil {
			t.Fatalf("attempt %d succeeded with a failing driver", attempt)
		}
		_, body := request(t, app, http.MethodGet, "/api/v1/admin/exports/"+id, adminToken, "")
		run := dataOf[exports.Run](t, body)
		if run.Status != wantStatus || run.Error != "could not store the export file" {
			t.Fatalf("after attempt %d run = %+v, want %s with a safe reason", attempt, run, wantStatus)
		}
	}
}

func TestExportRunFinalUpdateFailureIsRecordedAndCleanedUp(t *testing.T) {
	app, pool, driver := newExportApp(t)
	createEntryWithStatus(t, app, `{"type":"post","slug":"one","lang":"en","title":"One"}`, "published")
	status, body := request(t, app, http.MethodPost, "/api/v1/admin/exports", adminToken, `{"format":"json"}`)
	if status != http.StatusAccepted {
		t.Fatalf("create export status = %d body %s", status, body)
	}
	id := dataOf[exports.Run](t, body).ID.String()
	key := "exports/" + id + ".jsonl"

	// The file is stored, then the update that marks the run finished fails.
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_refuse_export_success() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'connection lost'; END $$;
		CREATE TRIGGER test_refuse_export_success BEFORE UPDATE ON export_runs
		FOR EACH ROW WHEN (NEW.status = 'succeeded') EXECUTE FUNCTION test_refuse_export_success()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS test_refuse_export_success ON export_runs;
			DROP FUNCTION IF EXISTS test_refuse_export_success()`); err != nil {
			t.Errorf("drop trigger: %v", err)
		}
	})

	cleanup := exports.NewCleanupWorker(pool, driver)
	for _, tc := range []struct {
		attempt    int
		wantStatus string
	}{{1, "queued"}, {exports.MaxAttempts, "failed"}} {
		if err := runExportJob(t, pool, driver, id, tc.attempt); err == nil {
			t.Fatalf("attempt %d succeeded although the final update failed", tc.attempt)
		}
		_, body := request(t, app, http.MethodGet, "/api/v1/admin/exports/"+id, adminToken, "")
		run := dataOf[exports.Run](t, body)
		if run.Status != tc.wantStatus || run.Error != "could not record the finished export" || run.Downloadable {
			t.Fatalf("after attempt %d run = %+v, want %s with a safe reason", tc.attempt, run, tc.wantStatus)
		}
		if err := cleanup.Work(t.Context(), nil); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		_, err := driver.Open(t.Context(), key)
		if tc.wantStatus == "queued" && err != nil {
			t.Fatalf("cleanup removed the file of a run that will be retried: %v", err)
		}
		if tc.wantStatus == "failed" && !errors.Is(err, storage.ErrNotFound) {
			t.Fatalf("file of a failed run after cleanup: err = %v, want not found", err)
		}
	}
}

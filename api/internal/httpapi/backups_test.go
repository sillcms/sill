package httpapi_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/testdb"
)

type backupEnv struct {
	app      *fiber.App
	pool     *pgxpool.Pool
	store    *backups.Store
	notifier *testdb.Notifier
	// session is an administrator's browser session cookie: only a session
	// may restore.
	session string
}

func newBackupApp(t *testing.T, configure ...func(*backups.Config)) backupEnv {
	t.Helper()
	dir := t.TempDir()
	driver, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	media, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := backupEnv{notifier: &testdb.Notifier{}}
	env.app, env.pool = newApp(t, func(d *httpapi.Deps) {
		jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(d.Pool), &river.Config{})
		if err != nil {
			t.Fatalf("river client: %v", err)
		}
		site := settings.NewStore(d.Pool, env.notifier)
		d.Settings, d.SiteSettings = site, site
		cfg := backups.Config{
			Dir: dir, Retention: 24 * 60 * 60 * 1e9, Media: media,
			Maintenance: site,
		}
		for _, apply := range configure {
			apply(&cfg)
		}
		env.store = backups.NewStore(d.Pool, jobs, driver, cfg)
		d.Backups = env.store
	})
	_, _, env.session = passwordUser(t, env.app, env.pool, auth.RoleAdministrator)
	return env
}

// restore posts body to path from the administrator's browser session, as
// the admin would.
func (env backupEnv) restore(t *testing.T, path, body string) (int, []byte) {
	t.Helper()
	return env.restoreWith(t, path, body, nil)
}

// restoreWith is restore with extra request headers.
func (env backupEnv) restoreWith(t *testing.T, path, body string, header http.Header) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set(auth.CSRFHeader, "1")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: env.session})
	resp, err := env.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// needTools skips when this machine cannot run pg_dump against the test
// database, as CI runners with an older client cannot.
func needTools(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if problem := backups.ToolsProblem(t.Context(), pool); problem != "" {
		t.Skip(problem)
	}
}

func runBackupJob(t *testing.T, s *backups.Store, id uuid.UUID) error {
	t.Helper()
	return backups.NewBackupWorker(s).Work(t.Context(), &river.Job[backups.BackupArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   backups.BackupArgs{BackupID: id},
	})
}

func runRestoreJob(t *testing.T, s *backups.Store, id uuid.UUID) error {
	t.Helper()
	return backups.NewRunWorker(s).Work(t.Context(), &river.Job[backups.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   backups.RunArgs{RunID: id},
	})
}

func takeBackup(t *testing.T, env backupEnv) backups.Backup {
	t.Helper()
	code, out := request(t, env.app, http.MethodPost, "/api/v1/admin/backups", adminToken, "")
	if code != http.StatusAccepted {
		t.Fatalf("create backup = %d %s", code, out)
	}
	b := dataOf[backups.Backup](t, out)
	if err := runBackupJob(t, env.store, b.ID); err != nil {
		t.Fatalf("backup job: %v", err)
	}
	code, out = request(t, env.app, http.MethodGet, "/api/v1/admin/backups/"+b.ID.String(), adminToken, "")
	if code != http.StatusOK {
		t.Fatalf("get backup = %d %s", code, out)
	}
	b = dataOf[backups.Backup](t, out)
	if b.Status != "succeeded" || !b.Downloadable || b.SizeBytes == 0 || b.SchemaVersion == 0 {
		t.Fatalf("backup after job = %+v", b)
	}
	return b
}

func TestBackupRoutesNeedTheBackupsCapability(t *testing.T) {
	env := newBackupApp(t)
	editor := roleToken(t, env.pool, "editor")
	for _, path := range []string{"/api/v1/admin/backups", "/api/v1/admin/backups/status"} {
		if code, _ := request(t, env.app, http.MethodGet, path, editor, ""); code != http.StatusForbidden {
			t.Fatalf("editor GET %s = %d, want 403", path, code)
		}
		if code, out := request(t, env.app, http.MethodGet, path, adminToken, ""); code != http.StatusOK {
			t.Fatalf("admin GET %s = %d %s", path, code, out)
		}
	}
	if code, _ := request(t, env.app, http.MethodPost, "/api/v1/admin/backups/"+uuid.NewString()+"/restore", editor,
		`{"confirm":"x"}`); code != http.StatusForbidden {
		t.Fatalf("editor restore = %d, want 403", code)
	}
}

func TestEditorBrowserSessionCannotRestoreBackup(t *testing.T) {
	env := newBackupApp(t)
	_, _, editorSession := passwordUser(t, env.app, env.pool, auth.RoleEditor)

	path := "/api/v1/admin/backups/" + uuid.NewString() + "/restore"
	code, out := cookieCall(t, env.app, http.MethodPost, path, editorSession, `{"confirm":"anything"}`)
	if code != http.StatusForbidden {
		t.Fatalf("editor session restore = %d %s, want 403", code, out)
	}
	var problem struct {
		Detail             string `json:"detail"`
		Code               string `json:"code"`
		RequiredCapability string `json:"required_capability"`
	}
	if err := json.Unmarshal(out, &problem); err != nil {
		t.Fatalf("decode restore problem %s: %v", out, err)
	}
	if problem.Detail != "forbidden" || problem.Code != "forbidden" || problem.RequiredCapability != string(auth.CapBackupsManage) {
		t.Errorf("editor session restore problem = %+v, want forbidden with required_capability %s", problem, auth.CapBackupsManage)
	}
	if n := restoreRuns(t, env.pool); n != 0 {
		t.Fatalf("restores queued = %d, want 0", n)
	}
}

func TestWritesAreRefusedWhileARestoreIsFenced(t *testing.T) {
	env := newBackupApp(t)
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, status, fenced) VALUES ($1, 'restore', 'running', true)`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"post","slug":"during-restore","lang":"en","title":"During restore"}`
	if code, out := request(t, env.app, http.MethodPost, "/api/v1/admin/entries", adminToken, body); code != http.StatusServiceUnavailable {
		t.Fatalf("write during restore = %d %s, want 503", code, out)
	}
	if code, out := request(t, env.app, http.MethodGet, "/api/v1/admin/entries", adminToken, ""); code != http.StatusOK {
		t.Fatalf("read during restore = %d %s", code, out)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE restore_drills SET fenced = false`); err != nil {
		t.Fatal(err)
	}
	if code, out := request(t, env.app, http.MethodPost, "/api/v1/admin/entries", adminToken, body); code != http.StatusCreated {
		t.Fatalf("write after restore = %d %s", code, out)
	}
}

func TestRestoreRefusesABackupFromADifferentMigrationSet(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	b := takeBackup(t, env)
	// A lower-numbered migration from a parallel branch, applied after the
	// backup: the newest version does not change.
	var missing int64
	if err := env.pool.QueryRow(t.Context(), `SELECT min(g) FROM generate_series(1, (SELECT max(version_id) FROM goose_db_version)) g
		WHERE g NOT IN (SELECT version_id FROM goose_db_version)`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, true)`, missing); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `DELETE FROM goose_db_version WHERE version_id = $1`, missing)
	})
	_, out := request(t, env.app, http.MethodGet, "/api/v1/admin/backups/"+b.ID.String()+"/restore-preview", adminToken, "")
	if p := dataOf[backups.Preview](t, out); p.CanRestore || len(p.Problems) != 1 {
		t.Fatalf("preview after a late migration = %s", out)
	}
	confirm, _ := json.Marshal(map[string]string{"confirm": backups.ConfirmPhrase(b)})
	if code, out := env.restore(t, "/api/v1/admin/backups/"+b.ID.String()+"/restore", string(confirm)); code != http.StatusConflict {
		t.Fatalf("restore after a late migration = %d %s, want 409", code, out)
	}
}

func TestBackupDownloadStatusAndDelete(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	b := takeBackup(t, env)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/backups/"+b.ID.String()+"/download", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	resp, err := env.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte("PGDMP")) || int64(len(body)) != b.SizeBytes {
		t.Fatalf("download = %d, %d bytes, prefix %q", resp.StatusCode, len(body), body[:min(5, len(body))])
	}

	code, out := request(t, env.app, http.MethodGet, "/api/v1/admin/backups/status", adminToken, "")
	st := dataOf[backups.Status](t, out)
	if code != http.StatusOK || st.LastBackup == nil || st.LastBackup.ID != b.ID || st.Storage.UsedBytes != b.SizeBytes || st.Storage.Files != 1 {
		t.Fatalf("status = %d %s", code, out)
	}

	if code, out := request(t, env.app, http.MethodDelete, "/api/v1/admin/backups/"+b.ID.String(), adminToken, ""); code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", code, out)
	}
	if code, _ := request(t, env.app, http.MethodGet, "/api/v1/admin/backups/"+b.ID.String(), adminToken, ""); code != http.StatusNotFound {
		t.Fatalf("get deleted backup = %d, want 404", code)
	}
}

func TestRestoreDrillReportsUnreadableMediaFiles(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO media (id, storage_key, filename, mime, size, sha256)
		VALUES ($1, 'missing/photo.jpg', 'photo.jpg', 'image/jpeg', 10, 'x')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	b := takeBackup(t, env)

	code, out := request(t, env.app, http.MethodPost, "/api/v1/admin/backups/drills", adminToken, "")
	if code != http.StatusAccepted {
		t.Fatalf("start drill = %d %s", code, out)
	}
	run := dataOf[backups.Run](t, out)
	if run.BackupID == nil || *run.BackupID != b.ID {
		t.Fatalf("drill backup = %v, want the newest backup %s", run.BackupID, b.ID)
	}
	if err := runRestoreJob(t, env.store, run.ID); err != nil {
		t.Fatalf("drill job: %v", err)
	}
	_, out = request(t, env.app, http.MethodGet, "/api/v1/admin/backups/drills/"+run.ID.String(), adminToken, "")
	run = dataOf[backups.Run](t, out)
	want := []backups.Problem{{Kind: "file", Subject: "missing/photo.jpg", Detail: "could not be read"}}
	if run.Status != "succeeded" || run.Result != "problems" || run.TablesChecked == 0 || run.FilesChecked != 1 || !slices.Equal(run.Problems, want) {
		t.Fatalf("drill = %s", out)
	}
	scratch := "cms_drill_" + hex.EncodeToString(run.ID[:8])
	var leftover int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_database WHERE datname = $1`, scratch).Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("scratch databases left = %d, err %v", leftover, err)
	}
}

func TestRestoreNeedsTypedConfirmationAndRestoresTheBackup(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	createEntryWithStatusForBackup(t, env.app, `{"type":"post","slug":"kept","lang":"en","title":"Kept"}`)
	b := takeBackup(t, env)
	createEntryWithStatusForBackup(t, env.app, `{"type":"post","slug":"added-later","lang":"en","title":"Added later"}`)
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO admin_sessions (id, user_id, token_hash, expires_at)
		SELECT $1, id, 'h', now() + interval '1 day' FROM users LIMIT 1`, uuid.New()); err != nil {
		t.Fatal(err)
	}

	code, out := request(t, env.app, http.MethodGet, "/api/v1/admin/backups/"+b.ID.String()+"/restore-preview", adminToken, "")
	p := dataOf[backups.Preview](t, out)
	if code != http.StatusOK || !p.CanRestore || p.Impact.EntriesCreated != 1 || p.Impact.EntriesPublished != 1 || p.ConfirmPhrase != backups.ConfirmPhrase(b) {
		t.Fatalf("preview = %d %s", code, out)
	}

	path := "/api/v1/admin/backups/" + b.ID.String() + "/restore"
	if code, out := env.restore(t, path, `{"confirm":"RESTORE"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("restore with a wrong confirmation = %d %s", code, out)
	}
	confirm, _ := json.Marshal(map[string]string{"confirm": p.ConfirmPhrase})
	code, out = env.restore(t, path, string(confirm))
	if code != http.StatusAccepted {
		t.Fatalf("restore = %d %s", code, out)
	}
	run := dataOf[backups.Run](t, out)
	if code, out := env.restore(t, path, string(confirm)); code != http.StatusConflict {
		t.Fatalf("second restore while one is queued = %d %s", code, out)
	}
	if err := runRestoreJob(t, env.store, run.ID); err != nil {
		t.Fatalf("restore job: %v", err)
	}

	_, out = request(t, env.app, http.MethodGet, "/api/v1/admin/backups/drills/"+run.ID.String(), adminToken, "")
	run = dataOf[backups.Run](t, out)
	if run.Status != "succeeded" || run.PreRestoreBackupID == nil {
		t.Fatalf("restore run = %s", out)
	}
	_, out = request(t, env.app, http.MethodGet, "/api/v1/admin/backups/drills?kind=restore", adminToken, "")
	if runs := dataOf[[]backups.Run](t, out); len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("restores listed = %s", out)
	}
	var slugs []string
	rows, err := env.pool.Query(t.Context(), `SELECT slug FROM entries WHERE lang = 'en' ORDER BY slug`)
	if err != nil {
		t.Fatal(err)
	}
	if slugs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slugs, []string{"kept"}) {
		t.Fatalf("entries after restore = %v, want [kept]", slugs)
	}
	var sessions int
	var maintenance bool
	if err := env.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM admin_sessions),
		coalesce((SELECT maintenance_mode FROM site_settings), false)`).Scan(&sessions, &maintenance); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 || maintenance {
		t.Fatalf("after restore: %d sessions, maintenance %v; want 0, false", sessions, maintenance)
	}
	if fenced, err := env.store.Fenced(t.Context()); err != nil || fenced {
		t.Fatalf("fenced after restore = %v, err %v", fenced, err)
	}
	if calls := env.notifier.Calls(); len(calls) != 2 || !slices.Equal(calls[1], []string{"site"}) {
		t.Fatalf("publish calls = %v, want maintenance on and off with the site tag", calls)
	}
	pre, err := env.store.Get(t.Context(), *run.PreRestoreBackupID)
	if err != nil || pre.Kind != "pre_restore" || pre.Status != "succeeded" {
		t.Fatalf("pre-restore backup = %+v, err %v", pre, err)
	}
}

func createEntryWithStatusForBackup(t *testing.T, app *fiber.App, body string) {
	t.Helper()
	code, out := request(t, app, http.MethodPost, "/api/v1/admin/entries", adminToken, body)
	if code != http.StatusCreated {
		t.Fatalf("create entry = %d %s", code, out)
	}
	id := dataOf[content.Entry](t, out).ID.String()
	if code, out := request(t, app, http.MethodPost, "/api/v1/admin/entries/"+id+"/status", adminToken, `{"status":"published"}`); code != http.StatusOK {
		t.Fatalf("publish entry = %d %s", code, out)
	}
}

func startOtherServer(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	other := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO server_heartbeats (id, hostname) VALUES ($1, 'api-2')`, other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM server_heartbeats WHERE id = $1`, other)
	})
}

func TestRestoreRefusesWhileAnotherServerIsRunningUnlessForced(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	b := takeBackup(t, env)
	startOtherServer(t, env.pool)

	_, out := request(t, env.app, http.MethodGet, "/api/v1/admin/backups/"+b.ID.String()+"/restore-preview", adminToken, "")
	if p := dataOf[backups.Preview](t, out); p.CanRestore || len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "api-2") {
		t.Fatalf("preview with another server running = %s", out)
	}
	path := "/api/v1/admin/backups/" + b.ID.String() + "/restore"
	confirm, _ := json.Marshal(map[string]any{"confirm": backups.ConfirmPhrase(b)})
	if code, out := env.restore(t, path, string(confirm)); code != http.StatusConflict ||
		!strings.Contains(string(out), "API server is running") {
		t.Fatalf("restore with another server running = %d %s, want 409", code, out)
	}
	forced, _ := json.Marshal(map[string]any{"confirm": backups.ConfirmPhrase(b), "force": true})
	code, out := env.restore(t, path, string(forced))
	if code != http.StatusAccepted {
		t.Fatalf("forced restore = %d %s", code, out)
	}
	run := dataOf[backups.Run](t, out)
	// The other server never answers, and the restore waits until its last sign
	// is 30 seconds old. Here that takes about 5.
	if _, err := env.pool.Exec(t.Context(), `UPDATE server_heartbeats SET last_seen = now() - interval '25 seconds' WHERE hostname = 'api-2'`); err != nil {
		t.Fatal(err)
	}
	if err := backups.NewRunWorker(env.store).Work(t.Context(), &river.Job[backups.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1},
		Args:   backups.RunArgs{RunID: run.ID, Force: true},
	}); err != nil {
		t.Fatalf("forced restore job: %v", err)
	}
	if run, err := env.store.GetRun(t.Context(), run.ID); err != nil || run.Status != "succeeded" {
		t.Fatalf("forced restore run = %+v, err %v", run, err)
	}
}

type maintenanceObserver struct {
	backups.MaintenanceSwitch
	before func(bool)
}

func (m maintenanceObserver) SetMaintenanceTx(ctx context.Context, tx pgx.Tx, on bool) error {
	m.before(on)
	return m.MaintenanceSwitch.SetMaintenanceTx(ctx, tx, on)
}

func TestRestoreRechecksPeersAfterRaisingFence(t *testing.T) {
	var pool *pgxpool.Pool
	env := newBackupApp(t, func(cfg *backups.Config) {
		cfg.Maintenance = maintenanceObserver{MaintenanceSwitch: cfg.Maintenance, before: func(on bool) {
			if on {
				startOtherServer(t, pool)
			}
		}}
	})
	pool = env.pool
	needTools(t, pool)
	b := takeBackup(t, env)
	confirm, _ := json.Marshal(map[string]any{"confirm": backups.ConfirmPhrase(b)})
	code, out := env.restore(t, "/api/v1/admin/backups/"+b.ID.String()+"/restore", string(confirm))
	if code != http.StatusAccepted {
		t.Fatalf("restore = %d %s", code, out)
	}
	run := dataOf[backups.Run](t, out)
	if err := runRestoreJob(t, env.store, run.ID); err == nil {
		t.Fatal("restore continued after a peer registered between preflight and fencing")
	}
	run, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil || run.Status != "failed" || !strings.Contains(run.Error, "API server is running") || run.PreRestoreBackupID != nil {
		t.Fatalf("restore run = %+v, err %v; want refusal before the pre-restore backup", run, err)
	}
	if fenced, err := env.store.Fenced(t.Context()); err != nil || fenced {
		t.Fatalf("fence after refusal = %v, err %v", fenced, err)
	}
	var maintenance bool
	if err := pool.QueryRow(t.Context(), `SELECT coalesce((SELECT maintenance_mode FROM site_settings), false)`).Scan(&maintenance); err != nil || maintenance {
		t.Fatalf("maintenance after refusal = %v, err %v", maintenance, err)
	}
}

func TestRestoreJobRefusesWhenAnotherServerStartedAfterItWasQueued(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	b := takeBackup(t, env)
	confirm, _ := json.Marshal(map[string]any{"confirm": backups.ConfirmPhrase(b)})
	code, out := env.restore(t, "/api/v1/admin/backups/"+b.ID.String()+"/restore", string(confirm))
	if code != http.StatusAccepted {
		t.Fatalf("restore = %d %s", code, out)
	}
	run := dataOf[backups.Run](t, out)
	startOtherServer(t, env.pool)
	if err := runRestoreJob(t, env.store, run.ID); err == nil {
		t.Fatal("restore job ran with another server up")
	}
	run, err := env.store.GetRun(t.Context(), run.ID)
	if err != nil || run.Status != "failed" || !strings.Contains(run.Error, "API server is running") || run.PreRestoreBackupID != nil {
		t.Fatalf("restore run = %+v, err %v; want refused before backing up the site", run, err)
	}
}

// restoreRuns counts the restores ever queued.
func restoreRuns(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM restore_drills WHERE kind = 'restore'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Acceptance checks 1 and 3 of https://github.com/sillcms/sill/issues/433:
// a token, or a session that also sends an Authorization header, gets 403
// before the backup is looked up.
func TestRestoreNeedsABrowserSession(t *testing.T) {
	env := newBackupApp(t)
	path := "/api/v1/admin/backups/" + uuid.NewString() + "/restore"
	body := `{"confirm":"anything"}`
	refused := func(t *testing.T, who string, code int, out []byte) {
		t.Helper()
		if code != http.StatusForbidden || !strings.Contains(string(out), "a browser session cookie is required") {
			t.Fatalf("%s restore = %d %s, want 403", who, code, out)
		}
	}
	code, out := request(t, env.app, http.MethodPost, path, adminToken, body)
	refused(t, "token", code, out)
	for _, value := range []string{"Bearer " + adminToken, "Basic Zm9vOmJhcg==", "Other x"} {
		code, out = env.restoreWith(t, path, body, http.Header{"Authorization": {value}})
		refused(t, "session with "+strings.Fields(value)[0], code, out)
	}
	// The session alone gets past the check to the backup lookup.
	if code, out := env.restore(t, path, body); code != http.StatusNotFound {
		t.Fatalf("session restore of a missing backup = %d %s, want 404", code, out)
	}
	if n := restoreRuns(t, env.pool); n != 0 {
		t.Fatalf("restores queued = %d, want 0", n)
	}
}

// Acceptance check 4 of https://github.com/sillcms/sill/issues/433: a token
// can't bring back a backup taken while Require approval was off.
func TestTokenCannotRestoreRequireApprovalOff(t *testing.T) {
	env := newBackupApp(t)
	needTools(t, env.pool)
	setApproval := func(on bool) {
		t.Helper()
		body, _ := json.Marshal(map[string]bool{"require_approval": on})
		if code, out := cookieCall(t, env.app, http.MethodPut, "/api/v1/admin/settings", env.session, string(body)); code != http.StatusOK {
			t.Fatalf("set require_approval %v = %d %s", on, code, out)
		}
	}
	t.Cleanup(func() {
		if _, err := env.pool.Exec(context.Background(), `UPDATE site_settings SET require_approval = false`); err != nil {
			t.Error(err)
		}
	})
	setApproval(true)
	setApproval(false)
	b := takeBackup(t, env)
	setApproval(true)

	confirm, _ := json.Marshal(map[string]string{"confirm": backups.ConfirmPhrase(b)})
	if code, out := request(t, env.app, http.MethodPost, "/api/v1/admin/backups/"+b.ID.String()+"/restore", adminToken, string(confirm)); code != http.StatusForbidden {
		t.Fatalf("token restore = %d %s, want 403", code, out)
	}
	if n := restoreRuns(t, env.pool); n != 0 {
		t.Fatalf("restores queued = %d, want 0", n)
	}
	_, out := request(t, env.app, http.MethodGet, "/api/v1/admin/settings", adminToken, "")
	if !strings.Contains(string(out), `"require_approval":true`) {
		t.Fatalf("settings after the refused restore = %s", out)
	}
}

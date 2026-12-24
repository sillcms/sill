package backups_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/auth"
	"gocms/api/internal/backups"
	"gocms/api/internal/content"
	"gocms/api/internal/httpapi"
	"gocms/api/internal/previews"
	"gocms/api/internal/settings"
	"gocms/api/internal/storage"
	"gocms/api/internal/terms"
	"gocms/api/internal/testdb"
)

// apiServer is one API server on the test database.
type apiServer struct {
	app   *fiber.App
	store *backups.Store
}

func newServer(t *testing.T, pool *pgxpool.Pool, files storage.Driver) apiServer {
	t.Helper()
	jobs, err := river.NewClient(riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	site := settings.NewStore(pool, &testdb.Notifier{})
	s := backups.NewStore(pool, jobs, files, backups.Config{Retention: time.Hour, Media: files, Maintenance: site})
	if err := s.RegisterHeartbeat(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = s.Heartbeat(ctx, func(err error) { t.Errorf("heartbeat: %v", err) })
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	return apiServer{
		app: httpapi.New(httpapi.Deps{
			Pool:         pool,
			Store:        content.NewStore(pool, &testdb.Notifier{}),
			Auth:         auth.NewStore(pool),
			Terms:        terms.NewStore(pool, &testdb.Notifier{}),
			Settings:     site,
			SiteSettings: site,
			Previews:     previews.NewStore(pool),
			Backups:      s,
		}),
		store: s,
	}
}

func (s apiServer) get(path, token string) (int, http.Header, string, error) {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := s.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body), err
}

func (s apiServer) backUp(t *testing.T) uuid.UUID {
	t.Helper()
	b, err := s.store.Create(t.Context(), uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := backups.NewBackupWorker(s.store).Work(t.Context(), &river.Job[backups.BackupArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1}, Args: backups.BackupArgs{BackupID: b.ID},
	}); err != nil {
		t.Fatal(err)
	}
	return b.ID
}

func (s apiServer) restore(t *testing.T, pool *pgxpool.Pool, backup uuid.UUID) error {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO restore_drills (id, kind, backup_id) VALUES ($1, 'restore', $2)`, id, backup); err != nil {
		t.Fatal(err)
	}
	return backups.NewRunWorker(s.store).Work(t.Context(), &river.Job[backups.RunArgs]{
		JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 1}, Args: backups.RunArgs{RunID: id, Force: true},
	})
}

// readSite is a site with two API servers that share its database.
type readSite struct {
	pool          *pgxpool.Pool
	first, second apiServer
	backup        uuid.UUID
	// reads are requests that answer 200, for visitors and with a token.
	reads []siteRead
}

type siteRead struct{ path, token string }

func newReadSite(t *testing.T) readSite {
	t.Helper()
	pool := testdb.Open(t)
	if problem := backups.ToolsProblem(t.Context(), pool); problem != "" {
		t.Skip(problem)
	}
	files, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backups.HeartbeatEvery(t, 100*time.Millisecond)
	s := readSite{pool: pool, first: newServer(t, pool, files), second: newServer(t, testdb.OpenWithParam(t, pool, "application_name", "second"), files)}
	admin := testdb.User(t, pool, "administrator")
	token, _, err := auth.NewStore(pool).CreateToken(t.Context(), admin, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO entries (id, translation_group, type, slug, lang, title, status, author_id, published_at)
		VALUES ($1, $1, 'post', 'hello', 'en', 'Hello', 'published', $2, now())`, entry, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO terms (id, translation_group, taxonomy, lang, slug, name)
		VALUES ($1, $1, 'category', 'en', 'news', 'News')`, uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := previews.NewStore(pool).Create(t.Context(), entry, &auth.User{ID: admin, Role: auth.RoleAdministrator}, nil); err != nil {
		t.Fatal(err)
	}
	s.backup = s.first.backUp(t)
	s.reads = []siteRead{
		{"/api/public/v1/terms?taxonomy=category&lang=en", ""},
		{"/api/public/v1/settings", ""},
		{"/api/public/v1/entries?type=post&lang=en", ""},
		{"/api/v1/admin/entries", token},
		{"/api/v1/admin/setup", token},
		{"/api/v1/admin/users", token},
		{"/api/v1/admin/entries/" + entry.String() + "/preview-links", token},
	}
	return s
}

// wantAll checks that server answers every read of the site with code.
func (s readSite) wantAll(t *testing.T, name string, server apiServer, code int) {
	t.Helper()
	for _, r := range s.reads {
		got, header, body, err := server.get(r.path, r.token)
		if err != nil || got != code {
			t.Errorf("the %s server answers GET %s with %d %s, %v; want %d", name, r.path, got, body, err, code)
		}
		if code == http.StatusServiceUnavailable && header.Get("Retry-After") == "" {
			t.Errorf("the %s server refuses GET %s without Retry-After", name, r.path)
		}
	}
}

func TestEveryServerRefusesReadsWhileTheDatabaseIsReplaced(t *testing.T) {
	s := newReadSite(t)
	s.wantAll(t, "first", s.first, http.StatusOK)
	s.wantAll(t, "second", s.second, http.StatusOK)

	resume := backups.HoldPgRestore(t)
	restored := make(chan error, 1)
	go func() { restored <- s.first.restore(t, s.pool, s.backup) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var locked bool
		if err := s.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks
			WHERE relation = 'webhook_endpoints'::regclass AND mode = 'AccessExclusiveLock' AND granted)`).Scan(&locked); err != nil {
			t.Fatal(err)
		}
		if locked {
			break
		}
		if time.Now().After(deadline) {
			resume()
			t.Fatalf("the restore has not locked the tables: %v", <-restored)
		}
	}
	s.wantAll(t, "first", s.first, http.StatusServiceUnavailable)
	s.wantAll(t, "second", s.second, http.StatusServiceUnavailable)
	for name, server := range map[string]apiServer{"first": s.first, "second": s.second} {
		for _, probe := range []string{"/healthz", "/readyz"} {
			if code, _, body, err := server.get(probe, ""); err != nil || code != http.StatusOK {
				t.Errorf("the %s server answers %s with %d %s, %v during a restore; want 200", name, probe, code, body, err)
			}
		}
	}
	resume()
	if err := <-restored; err != nil {
		t.Fatalf("restore: %v", err)
	}
	s.wantAll(t, "first", s.first, http.StatusOK)
	for deadline := time.Now().Add(10 * time.Second); s.second.store.ReadsStopped() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	s.wantAll(t, "second", s.second, http.StatusOK)
}

func TestRestoresSucceedUnderConstantReads(t *testing.T) {
	s := newReadSite(t)
	var stop atomic.Bool
	var mu sync.Mutex
	answers := map[string]int{}
	var readers sync.WaitGroup
	for i := range 16 {
		server := s.first
		if i%2 == 1 {
			server = s.second
		}
		readers.Go(func() {
			for n := i; !stop.Load(); n++ {
				r := s.reads[n%len(s.reads)]
				code, _, body, err := server.get(r.path, r.token)
				answer := http.StatusText(code)
				switch {
				case err != nil || code != http.StatusOK && code != http.StatusServiceUnavailable:
					answer = fmt.Sprintf("GET %s = %d %s, %v", r.path, code, body, err)
				case code == http.StatusServiceUnavailable:
					time.Sleep(time.Millisecond)
				}
				mu.Lock()
				answers[answer]++
				mu.Unlock()
			}
		})
	}
	const restores = 3
	failed := 0
	for range restores {
		if err := s.first.restore(t, s.pool, s.backup); err != nil {
			failed++
			t.Logf("restore: %v", err)
		}
	}
	stop.Store(true)
	readers.Wait()
	if failed > 0 {
		t.Errorf("%d of %d restores failed", failed, restores)
	}
	for answer, n := range answers {
		if answer != http.StatusText(http.StatusOK) && answer != http.StatusText(http.StatusServiceUnavailable) {
			t.Errorf("%d reads: %s", n, answer)
		}
	}
	if answers[http.StatusText(http.StatusServiceUnavailable)] == 0 {
		t.Error("no read was refused")
	}
	t.Logf("answers: %v", answers)
}

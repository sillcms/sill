package deploy

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

var (
	ErrSiteZipBusy        = db.Conflict("site files are already being created")
	ErrSiteZipNotReady    = db.Conflict("site files are not ready to download")
	ErrSiteZipUnavailable = db.Conflict("this server cannot build static files")
)

const (
	SiteZipQueue = "site-zips"

	reasonSiteZipFailed = "The files could not be created; the server log has the details."
	siteZipStateFile    = ".site-zip.json"
)

// SiteZipArgs is the River job that builds the static site into a temporary
// output and packages it. Jobs are unique in their queue while active, so one
// creation runs at a time even with several API replicas.
type SiteZipArgs struct {
	Token string `json:"token"`
}

func (SiteZipArgs) Kind() string { return "site_zip" }

func (SiteZipArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       SiteZipQueue,
		MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{
			ByQueue: true,
			ByState: []rivertype.JobState{
				rivertype.JobStateAvailable,
				rivertype.JobStatePending,
				rivertype.JobStateRetryable,
				rivertype.JobStateRunning,
				rivertype.JobStateScheduled,
			},
		},
	}
}

// SiteZipStatus is what the admin needs to offer or explain the self-hosted
// site files. Files, SizeBytes and CreatedAt describe the last finished ZIP;
// they stay filled while a replacement is built or fails.
type SiteZipStatus struct {
	Status        string     `json:"status"`
	SiteURL       string     `json:"site_url"`
	Missing       []string   `json:"missing,omitempty"`
	Files         int        `json:"files,omitempty"`
	SizeBytes     int64      `json:"size_bytes,omitempty"`
	CreatedAt     *time.Time `json:"created_at,omitempty"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	PagesDone     int        `json:"pages_done,omitempty"`
	PagesTotal    int        `json:"pages_total,omitempty"`
	FailureReason string     `json:"failure_reason,omitempty"`
	FailedPage    string     `json:"failed_page,omitempty"`
}

type siteZipState struct {
	Token string `json:"token,omitempty"`
	File  string `json:"file,omitempty"`
	SiteZipStatus
}

func siteZipFileName(token string) string {
	return ".site-zip-" + token + ".zip"
}

type siteZipJobInserter interface {
	Insert(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// SiteZipStore coordinates the one downloadable site ZIP kept beside the
// static output. The file is outside STATIC_OUTPUT_DIR/current, so creating
// it never changes what visitors are served.
type SiteZipStore struct {
	pool      *pgxpool.Pool
	jobs      siteZipJobInserter
	publisher *StaticPublisher
	siteURL   string
	mu        sync.Mutex
}

func NewSiteZipStore(pool *pgxpool.Pool, jobs siteZipJobInserter, publisher *StaticPublisher, siteURL string) *SiteZipStore {
	return &SiteZipStore{pool: pool, jobs: jobs, publisher: publisher, siteURL: strings.TrimRight(siteURL, "/")}
}

// Create queues the one active creation and returns its state. The state is
// written after the unique job insert wins; a duplicate insert never replaces
// the state of the creation already running. A fast worker can already have
// finished, and then Create returns that outcome instead of replacing it.
func (s *SiteZipStore) Create(ctx context.Context) (SiteZipStatus, error) {
	if missing := s.missingSetup(); len(missing) != 0 {
		return SiteZipStatus{Status: "unavailable", SiteURL: s.siteURL, Missing: missing}, ErrSiteZipUnavailable
	}
	token := uuid.NewString()
	res, err := s.jobs.Insert(ctx, SiteZipArgs{Token: token}, nil)
	if err != nil {
		return SiteZipStatus{}, err
	}
	if res.UniqueSkippedAsDuplicate {
		return SiteZipStatus{}, ErrSiteZipBusy
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readState()
	if err != nil {
		return SiteZipStatus{}, err
	}
	if state.Token == token && (state.Status == "ready" || state.Status == "failed") {
		return state.SiteZipStatus, nil
	}
	next := siteZipState{
		Token: token,
		File:  state.File,
		SiteZipStatus: SiteZipStatus{
			Status:    "running",
			SiteURL:   s.siteURL,
			Files:     state.Files,
			SizeBytes: state.SizeBytes,
			CreatedAt: state.CreatedAt,
			StartedAt: &now,
		},
	}
	if err := s.writeState(next); err != nil {
		return SiteZipStatus{}, err
	}
	return next.SiteZipStatus, nil
}

func (s *SiteZipStore) Status(ctx context.Context) (SiteZipStatus, error) {
	st, _, err := s.status(ctx)
	return st, err
}

func (s *SiteZipStore) status(ctx context.Context) (SiteZipStatus, siteZipState, error) {
	// River completes a job only after Work returns, and Work writes its outcome
	// first. Reading the state after this query cannot turn that outcome back
	// into a failed run.
	active, err := s.activeToken(ctx)
	if err != nil {
		return SiteZipStatus{}, siteZipState{}, err
	}
	s.mu.Lock()
	state, err := s.readState()
	s.mu.Unlock()
	if err != nil {
		return SiteZipStatus{}, siteZipState{}, err
	}
	st := state.SiteZipStatus
	if st.Status == "" {
		st = SiteZipStatus{Status: "none", SiteURL: s.siteURL}
	}
	if active != "" && (state.Token != active || (st.Status != "ready" && st.Status != "failed")) {
		st.Status = "running"
	}
	if active == "" && st.Status == "running" {
		st.Status = "failed"
		st.FailureReason = reasonSiteZipFailed
	}
	if missing := s.missingSetup(); len(missing) != 0 {
		st.Status = "unavailable"
		st.Missing = missing
	}
	if st.SiteURL == "" {
		st.SiteURL = s.siteURL
	}
	zipPath := s.zipPath(state.File)
	if zipPath == "" {
		st.Files, st.SizeBytes = 0, 0
		st.CreatedAt = nil
		if st.Status == "ready" {
			st.Status = "none"
		}
	} else if _, err := os.Stat(zipPath); errors.Is(err, fs.ErrNotExist) {
		st.Files, st.SizeBytes = 0, 0
		st.CreatedAt = nil
		if st.Status == "ready" {
			st.Status = "none"
		}
	}
	return st, state, nil
}

// Open returns the last finished ZIP. A later failed or running creation does
// not remove it, so it stays downloadable until a replacement succeeds. The
// caller closes the file.
func (s *SiteZipStore) Open(ctx context.Context) (SiteZipStatus, io.ReadCloser, error) {
	st, state, err := s.status(ctx)
	if err != nil {
		return st, nil, err
	}
	if st.CreatedAt == nil {
		return st, nil, ErrSiteZipNotReady
	}
	file, err := os.Open(s.zipPath(state.File))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil, ErrSiteZipNotReady
	}
	if err != nil {
		return st, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return st, nil, err
	}
	st.SizeBytes = info.Size()
	return st, file, nil
}

func (s *SiteZipStore) activeToken(ctx context.Context) (string, error) {
	var token string
	err := s.pool.QueryRow(ctx, `SELECT COALESCE((SELECT args->>'token' FROM river_job
		WHERE kind = $1 AND state IN ('available', 'pending', 'retryable', 'running', 'scheduled')
		ORDER BY id DESC LIMIT 1), '')`, SiteZipArgs{}.Kind()).Scan(&token)
	return token, err
}

func (s *SiteZipStore) missingSetup() []string {
	missing := []string{}
	webDir := staticValueOr(s.publisher.WebDir, "../web")
	if info, err := os.Stat(webDir); err != nil || !info.IsDir() {
		missing = append(missing, "web_dir")
	}
	outputDir := staticValueOr(s.publisher.OutputDir, "./data/site")
	if info, err := os.Stat(outputDir); err != nil || !info.IsDir() {
		missing = append(missing, "output_dir")
	}
	return missing
}

func (s *SiteZipStore) outputDir() (string, error) {
	return filepath.Abs(staticValueOr(s.publisher.OutputDir, "./data/site"))
}

func (s *SiteZipStore) zipPath(name string) string {
	if name == "" || filepath.Base(name) != name {
		return ""
	}
	dir, err := s.outputDir()
	if err != nil {
		return filepath.Join(staticValueOr(s.publisher.OutputDir, "./data/site"), name)
	}
	return filepath.Join(dir, name)
}

func (s *SiteZipStore) statePath() string {
	dir, err := s.outputDir()
	if err != nil {
		return filepath.Join(staticValueOr(s.publisher.OutputDir, "./data/site"), siteZipStateFile)
	}
	return filepath.Join(dir, siteZipStateFile)
}

// readState reads the state file. The caller holds s.mu when it may write
// afterwards.
func (s *SiteZipStore) readState() (siteZipState, error) {
	body, err := os.ReadFile(s.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return siteZipState{SiteZipStatus: SiteZipStatus{Status: "none", SiteURL: s.siteURL}}, nil
	}
	if err != nil {
		return siteZipState{}, err
	}
	var state siteZipState
	if err := json.Unmarshal(body, &state); err != nil {
		return siteZipState{}, fmt.Errorf("read site ZIP state: %w", err)
	}
	return state, nil
}

func (s *SiteZipStore) writeState(state siteZipState) error {
	state.SiteURL = s.siteURL
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := s.statePath()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".site-zip-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(body); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	keep = true
	return nil
}

func (s *SiteZipStore) noteProgress(token string, done int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readState()
	if err != nil || state.Token != token || state.Status != "running" {
		return
	}
	state.PagesDone = done
	_ = s.writeState(state)
}

func (s *SiteZipStore) finish(token string, outcome func(*siteZipState)) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readState()
	if err != nil {
		return "", err
	}
	if state.Status == "running" && state.Token != token {
		return "", nil
	}
	// A terminal state has no active creation, so this worker's outcome can
	// replace it even when Create has not written the running state yet.
	previousFile := state.File
	state.Token = token
	outcome(&state)
	if err := s.writeState(state); err != nil {
		return "", err
	}
	if state.File == previousFile {
		return "", nil
	}
	return previousFile, nil
}

type siteZipBuildResult struct {
	file      string
	files     int
	sizeBytes int64
	pages     int
}

func (s *SiteZipStore) build(ctx context.Context, token string) (siteZipBuildResult, error) {
	outputDir, err := s.outputDir()
	if err != nil {
		return siteZipBuildResult{}, err
	}
	lock, err := db.LockSession(ctx, s.pool, staticBuildLockKey)
	if err != nil {
		return siteZipBuildResult{}, fmt.Errorf("static build lock: %w", err)
	}
	defer db.CloseSession(lock)

	sandbox := filepath.Join(outputDir, ".zip-build-"+token)
	if err := os.MkdirAll(sandbox, 0o755); err != nil {
		return siteZipBuildResult{}, err
	}
	defer func() { _ = os.RemoveAll(sandbox) }()

	var pages atomic.Int64
	publisher := *s.publisher
	publisher.OutputDir = sandbox
	publisher.Active = nil
	publisher.BuildProgress = func(done int) {
		pages.Store(int64(done))
		s.noteProgress(token, done)
	}
	if err := publisher.Publish(ctx, PublishEvent{buildLocked: true}); err != nil {
		return siteZipBuildResult{}, err
	}
	buildDir, err := filepath.EvalSymlinks(filepath.Join(sandbox, "current"))
	if err != nil {
		return siteZipBuildResult{}, fmt.Errorf("read the finished static build: %w", err)
	}
	zipName := siteZipFileName(token)
	zipPath := filepath.Join(outputDir, zipName)
	if err := WriteSiteZip(ctx, buildDir, zipPath); err != nil {
		return siteZipBuildResult{}, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(zipPath)
		}
	}()
	info, err := os.Stat(zipPath)
	if err != nil {
		return siteZipBuildResult{}, err
	}
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return siteZipBuildResult{}, err
	}
	files := len(reader.File)
	if err := reader.Close(); err != nil {
		return siteZipBuildResult{}, err
	}
	keep = true
	return siteZipBuildResult{file: zipName, files: files, sizeBytes: info.Size(), pages: int(pages.Load())}, nil
}

// SiteZipWorker runs the queued creation. A build failure is recorded in the
// state file and the job completes, because rebuilding the same unchanged
// input immediately would only fail again; the admin can start another run.
type SiteZipWorker struct {
	river.WorkerDefaults[SiteZipArgs]
	store *SiteZipStore
}

func NewSiteZipWorker(store *SiteZipStore) *SiteZipWorker {
	return &SiteZipWorker{store: store}
}

func (w *SiteZipWorker) Timeout(*river.Job[SiteZipArgs]) time.Duration {
	return 2*w.store.publisher.buildTimeout() + time.Minute
}

func (w *SiteZipWorker) Work(ctx context.Context, job *river.Job[SiteZipArgs]) error {
	result, err := w.store.build(ctx, job.Args.Token)
	if err != nil {
		reason, page := failureOf(err)
		if reason == ReasonOther {
			reason = reasonSiteZipFailed
		}
		finished := time.Now().UTC()
		if _, writeErr := w.store.finish(job.Args.Token, func(state *siteZipState) {
			state.Status = "failed"
			state.FinishedAt = &finished
			state.FailureReason = reason
			state.FailedPage = page
		}); writeErr != nil {
			return writeErr
		}
		slog.ErrorContext(ctx, "site ZIP creation failed", "event", "deploy.site_zip_failed", "err", err)
		return nil
	}
	finished := time.Now().UTC()
	replaced, err := w.store.finish(job.Args.Token, func(state *siteZipState) {
		state.Status = "ready"
		state.File = result.file
		state.Files = result.files
		state.SizeBytes = result.sizeBytes
		state.CreatedAt = &finished
		state.FinishedAt = &finished
		state.PagesDone = result.pages
		state.PagesTotal = result.pages
		state.FailureReason = ""
		state.FailedPage = ""
	})
	if err != nil {
		_ = os.Remove(w.store.zipPath(result.file))
		return err
	}
	if replaced != "" {
		if err := os.Remove(w.store.zipPath(replaced)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.WarnContext(ctx, "remove replaced site ZIP", "event", "deploy.site_zip_replace_cleanup", "err", err)
		}
	}
	return nil
}

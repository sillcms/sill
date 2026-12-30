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
	"github.com/jackc/pgx/v5"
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

	siteZipStatusAttempts = 3
	siteZipOpenAttempts   = 3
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
// they stay filled while a replacement is built or fails. SiteURL is the
// address that ZIP was made for, or the server's own before there is one.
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
	// JobCreatedAt tells a leftover job from a newer one. A job number cannot:
	// a database made new beside an old output folder counts from 1 again.
	JobCreatedAt time.Time `json:"job_created_at,omitzero"`
	File         string    `json:"file,omitempty"`
	// ZipSiteURL is apart from site_url, which every write stamps with the
	// writing server's address.
	ZipSiteURL string `json:"zip_site_url,omitempty"`
	SiteZipStatus
}

type siteZipJobRow struct {
	id        int64
	token     string
	state     rivertype.JobState
	createdAt time.Time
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

	beforeOpenHook        func()
	beforeFinishWriteHook func()
}

func NewSiteZipStore(pool *pgxpool.Pool, jobs siteZipJobInserter, publisher *StaticPublisher, siteURL string) *SiteZipStore {
	return &SiteZipStore{pool: pool, jobs: jobs, publisher: publisher, siteURL: strings.TrimRight(siteURL, "/")}
}

// Create queues the one active creation and answers that it is running. The
// worker owns the state file, so Create only carries the finished ZIP's fields
// forward in its answer.
func (s *SiteZipStore) Create(ctx context.Context) (SiteZipStatus, error) {
	if missing := s.missingSetup(); len(missing) != 0 {
		return SiteZipStatus{Status: "unavailable", SiteURL: s.siteURL, Missing: missing}, ErrSiteZipUnavailable
	}
	// Read first: once the job is queued, the creation must not answer an error.
	state, err := s.readState()
	if err != nil {
		return SiteZipStatus{}, err
	}
	token := uuid.NewString()
	res, err := s.jobs.Insert(ctx, SiteZipArgs{Token: token}, nil)
	if err != nil {
		return SiteZipStatus{}, err
	}
	if res.UniqueSkippedAsDuplicate {
		return SiteZipStatus{}, ErrSiteZipBusy
	}
	st := SiteZipStatus{Status: "running", SiteURL: s.siteURL}
	s.applyFinishedZip(&st, state)
	return st, nil
}

func (s *SiteZipStore) Status(ctx context.Context) (SiteZipStatus, error) {
	st, _, err := s.status(ctx)
	return st, err
}

func (s *SiteZipStore) status(ctx context.Context) (SiteZipStatus, siteZipState, error) {
	job, hasJob, state, changing, err := s.consistentJobAndState(ctx)
	if err != nil {
		return SiteZipStatus{}, siteZipState{}, err
	}
	return s.resolveStatus(job, hasJob, state, changing), state, nil
}

func (s *SiteZipStore) consistentJobAndState(ctx context.Context) (siteZipJobRow, bool, siteZipState, bool, error) {
	var lastJob siteZipJobRow
	var lastHasJob bool
	var lastState siteZipState
	for range siteZipStatusAttempts {
		first, hasFirst, err := s.newestJob(ctx)
		if err != nil {
			return siteZipJobRow{}, false, siteZipState{}, false, err
		}
		state, err := s.readState()
		if err != nil {
			return siteZipJobRow{}, false, siteZipState{}, false, err
		}
		second, hasSecond, err := s.newestJob(ctx)
		if err != nil {
			return siteZipJobRow{}, false, siteZipState{}, false, err
		}
		lastJob, lastHasJob, lastState = second, hasSecond, state
		if hasFirst == hasSecond && (!hasFirst || first == second) {
			return second, hasSecond, state, false, nil
		}
	}
	return lastJob, lastHasJob, lastState, true, nil
}

func (s *SiteZipStore) resolveStatus(job siteZipJobRow, hasJob bool, state siteZipState, changing bool) SiteZipStatus {
	st := SiteZipStatus{Status: "none", SiteURL: s.siteURL}
	outcome := state.SiteZipStatus
	if hasJob && !siteZipActiveState(job.state) && job.createdAt.Before(state.JobCreatedAt) {
		hasJob = false
	}
	switch {
	case changing:
		st.Status = "running"
	case hasJob && siteZipActiveState(job.state):
		st.Status = "running"
		if state.Token == job.token {
			st.StartedAt = outcome.StartedAt
			st.PagesDone = outcome.PagesDone
			st.PagesTotal = outcome.PagesTotal
		}
	case hasJob:
		if state.Token == job.token && siteZipTerminalState(outcome.Status) {
			copySiteZipOutcome(&st, outcome)
		} else {
			st.Status = "failed"
			st.FailureReason = reasonSiteZipFailed
		}
	default:
		if siteZipTerminalState(outcome.Status) {
			copySiteZipOutcome(&st, outcome)
		} else if outcome.Status == "running" {
			st.Status = "failed"
			st.FailureReason = reasonSiteZipFailed
		}
	}
	zipPresent := s.applyFinishedZip(&st, state)
	if st.Status == "ready" && !zipPresent {
		st.Status = "none"
	}
	if missing := s.missingSetup(); len(missing) != 0 {
		st.Status = "unavailable"
		st.Missing = missing
	}
	return st
}

func siteZipActiveState(state rivertype.JobState) bool {
	switch state {
	case rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable, rivertype.JobStateRunning, rivertype.JobStateScheduled:
		return true
	}
	return false
}

func siteZipTerminalState(status string) bool {
	return status == "ready" || status == "failed"
}

func copySiteZipOutcome(dst *SiteZipStatus, outcome SiteZipStatus) {
	dst.Status = outcome.Status
	dst.StartedAt = outcome.StartedAt
	dst.FinishedAt = outcome.FinishedAt
	dst.PagesDone = outcome.PagesDone
	dst.PagesTotal = outcome.PagesTotal
	dst.FailureReason = outcome.FailureReason
	dst.FailedPage = outcome.FailedPage
}

func (s *SiteZipStore) applyFinishedZip(st *SiteZipStatus, state siteZipState) bool {
	zipPath := s.zipPath(state.File)
	if zipPath == "" {
		return false
	}
	if _, err := os.Stat(zipPath); errors.Is(err, fs.ErrNotExist) {
		return false
	}
	st.SiteURL = state.ZipSiteURL
	st.Files = state.Files
	st.SizeBytes = state.SizeBytes
	st.CreatedAt = state.CreatedAt
	return true
}

// Open returns the last finished ZIP. A later failed or running creation does
// not remove it, so it stays downloadable until a replacement succeeds. The
// caller closes the file.
func (s *SiteZipStore) Open(ctx context.Context) (SiteZipStatus, io.ReadCloser, error) {
	for attempt := 0; attempt < siteZipOpenAttempts; attempt++ {
		st, state, err := s.status(ctx)
		if err != nil {
			return st, nil, err
		}
		if st.CreatedAt == nil {
			if state.File != "" && attempt+1 < siteZipOpenAttempts {
				continue
			}
			return st, nil, ErrSiteZipNotReady
		}
		if s.beforeOpenHook != nil {
			s.beforeOpenHook()
		}
		file, err := os.Open(s.zipPath(state.File))
		if errors.Is(err, fs.ErrNotExist) {
			if attempt+1 == siteZipOpenAttempts {
				return st, nil, ErrSiteZipNotReady
			}
			continue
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
	return SiteZipStatus{}, nil, ErrSiteZipNotReady
}

func (s *SiteZipStore) newestJob(ctx context.Context) (siteZipJobRow, bool, error) {
	var job siteZipJobRow
	var state string
	err := s.pool.QueryRow(ctx, `SELECT id, COALESCE(args->>'token', ''), state, created_at FROM river_job
		WHERE kind = $1 ORDER BY id DESC LIMIT 1`, SiteZipArgs{}.Kind()).Scan(&job.id, &job.token, &state, &job.createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return siteZipJobRow{}, false, nil
	}
	if err != nil {
		return siteZipJobRow{}, false, err
	}
	job.state = rivertype.JobState(state)
	return job, true, nil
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

// published reports whether the run with this token already finished its ZIP.
func (s *SiteZipStore) published(token string) (bool, error) {
	state, err := s.readState()
	if err != nil || state.Token != token || state.Status != "ready" {
		return false, err
	}
	_, err = os.Stat(s.zipPath(state.File))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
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

func (s *SiteZipStore) start(token string, jobCreatedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readState()
	if err != nil {
		return err
	}
	started := time.Now().UTC()
	return s.writeState(siteZipState{
		Token:        token,
		JobCreatedAt: jobCreatedAt.UTC(),
		File:         state.File,
		ZipSiteURL:   state.ZipSiteURL,
		SiteZipStatus: SiteZipStatus{
			Status:    "running",
			Files:     state.Files,
			SizeBytes: state.SizeBytes,
			CreatedAt: state.CreatedAt,
			StartedAt: &started,
		},
	})
}

func (s *SiteZipStore) finish(token string, outcome func(*siteZipState)) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, err := s.readState()
	if err != nil {
		return "", err
	}
	previousFile := state.File
	state.Token = token
	outcome(&state)
	if s.beforeFinishWriteHook != nil {
		s.beforeFinishWriteHook()
	}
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
	// The queue runs a job again when the process ended before it recorded the
	// completion. Building again could lose the ZIP already published.
	if done, err := w.store.published(job.Args.Token); err != nil || done {
		return err
	}
	if err := w.store.start(job.Args.Token, job.CreatedAt); err != nil {
		return err
	}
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
		state.ZipSiteURL = w.store.siteURL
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

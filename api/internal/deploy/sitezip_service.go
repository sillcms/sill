package deploy

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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

func (s *SiteZipStore) Status(context.Context) (SiteZipStatus, error) {
	st := SiteZipStatus{Status: "none", SiteURL: s.siteURL}
	if missing := s.missingSetup(); len(missing) != 0 {
		st.Status = "unavailable"
		st.Missing = missing
	}
	return st, nil
}

func (s *SiteZipStore) Create(context.Context) (SiteZipStatus, error) {
	if missing := s.missingSetup(); len(missing) != 0 {
		return SiteZipStatus{Status: "unavailable", SiteURL: s.siteURL, Missing: missing}, ErrSiteZipUnavailable
	}
	return SiteZipStatus{}, ErrSiteZipNotReady
}

func (s *SiteZipStore) Open(context.Context) (SiteZipStatus, io.ReadCloser, error) {
	return SiteZipStatus{}, nil, ErrSiteZipNotReady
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

// Package importer scans WordPress export (WXR) files as resumable River
// jobs. A scan never writes entries, users, terms, media, menus or redirects:
// it records run state, checkpoints and the WordPress object identities later
// import slices use to map source objects onto Sill rows. Uploads are kept in
// object storage under the export driver's private directory so a stopped job
// can resume without the client sending the file again.
package importer

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

const (
	// MaxWXRBytes caps one WXR upload. The file is parsed twice (validate,
	// then scan) and every element is held at most once, so the cap bounds
	// scan memory and the time one job holds its worker.
	MaxWXRBytes = 64 << 20
	// KeyPrefix is the object-storage directory uploads are written under.
	// The directory lives inside EXPORT_DIR, which is never served publicly.
	KeyPrefix = "wordpress-imports"
	// Queue is the River queue scan jobs run on.
	Queue = "wordpress-imports"
	// MaxAttempts bounds River retries of one scan job.
	MaxAttempts = 3

	maxWXRItems    = 50000
	maxWXRElements = 2000000
	maxWXRDepth    = 64
	maxFieldBytes  = 1 << 20
)

var (
	ErrNotFound   = db.NotFound("not found")
	ErrComplete   = db.Conflict("import run is already complete")
	ErrNotScanRun = db.Conflict("only a scan run can be retried this way")
)

// ErrTooLarge means the upload exceeded MaxWXRBytes. The HTTP layer maps it
// to 413.
var ErrTooLarge = errTooLarge{}

type errTooLarge struct{}

func (errTooLarge) Error() string { return "file is too large" }

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

// UnsupportedItem is one post, page or custom object whose body or metadata
// uses a page builder Sill does not convert. The scan reports it; it never
// claims the markup will be converted.
type UnsupportedItem struct {
	PostID   string   `json:"post_id"`
	Type     string   `json:"type"`
	Title    string   `json:"title"`
	Builders []string `json:"builders"`
	Reason   string   `json:"reason"`
}

// PermalinkReport partitions the published posts and pages whose source
// permalink either matches the path Sill would serve them at (kept) or does
// not (need_redirect).
type PermalinkReport struct {
	Kept         int `json:"kept"`
	NeedRedirect int `json:"need_redirect"`
}

// Report is what a finished scan counted. UnsupportedPostTypes maps each
// custom post type name to its object count; none of them have a Sill target
// yet. PageBuilders lists the builders detected anywhere in the export.
type Report struct {
	Posts                int               `json:"posts"`
	Pages                int               `json:"pages"`
	Categories           int               `json:"categories"`
	Tags                 int               `json:"tags"`
	Authors              int               `json:"authors"`
	Media                int               `json:"media"`
	Menus                int               `json:"menus"`
	Comments             int               `json:"comments"`
	UnsupportedPostTypes map[string]int    `json:"unsupported_post_types"`
	UnsupportedContent   int               `json:"unsupported_content"`
	Unsupported          []UnsupportedItem `json:"unsupported"`
	PageBuilders         []string          `json:"page_builders"`
	Permalinks           PermalinkReport   `json:"permalinks"`
}

// ObjectIdentity is one stable WordPress object key inside one source. Kind
// is one of post, page, custom_post, media, menu, menu_item, term, author or
// comment; SourceID is the object's WordPress ID (or login/slug when the
// export carries no numeric ID). Identities are stable across scans of the
// same file because they come only from the file, not from scan order.
type ObjectIdentity struct {
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"`
	Hash     string `json:"hash"`
}

// Checkpoint is the resumable scan position exposed with a run.
type Checkpoint struct {
	Phase        string    `json:"phase"`
	OffsetBytes  int64     `json:"offset_bytes"`
	ElementsDone int       `json:"elements_done"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Run struct {
	ID         uuid.UUID   `json:"id"`
	Mode       string      `json:"mode"`
	Source     string      `json:"source"`
	SourceRef  string      `json:"source_ref"`
	Filename   string      `json:"filename"`
	SizeBytes  int64       `json:"size_bytes"`
	SHA256     string      `json:"sha256"`
	Status     string      `json:"status"`
	Report     *Report     `json:"report,omitempty"`
	Error      string      `json:"error"`
	CreatedBy  *uuid.UUID  `json:"created_by"`
	CreatedAt  time.Time   `json:"created_at"`
	StartedAt  *time.Time  `json:"started_at"`
	FinishedAt *time.Time  `json:"finished_at"`
	Checkpoint *Checkpoint `json:"checkpoint,omitempty"`

	storageKey string
}

// RunArgs is the River job that scans one uploaded WXR file. Jobs are unique
// by args while active, so retrying a run never starts a second concurrent
// scan of it.
type RunArgs struct {
	RunID uuid.UUID `json:"run_id" river:"unique"`
}

func (RunArgs) Kind() string { return "wordpress_import_scan" }

func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       Queue,
		MaxAttempts: MaxAttempts,
		UniqueOpts: river.UniqueOpts{
			ByArgs: true,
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

type jobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

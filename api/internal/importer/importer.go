// Package importer scans and imports WordPress export (WXR) files as
// resumable River jobs. A scan never writes entries, users, terms, media,
// menus or redirects: it records run state, checkpoints and the WordPress
// object identities an import uses to map source objects onto Sill rows.
// Uploads are kept in object storage under the export driver's private
// directory so a stopped job can resume without the client sending the file
// again.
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
	// MaxWXRBytes caps one WXR upload, bounding the file a scan or import
	// job parses and the time one job holds its worker.
	MaxWXRBytes = 64 << 20
	// KeyPrefix is the object-storage directory uploads are written under.
	// The directory lives inside EXPORT_DIR, which is never served publicly.
	KeyPrefix = "wordpress-imports"
	// Queue is the River queue WordPress import jobs run on.
	Queue = "wordpress-imports"
	// MaxAttempts bounds River retries of one scan or import job.
	MaxAttempts = 3

	maxWXRItems    = 50000
	maxWXRElements = 2000000
	maxWXRDepth    = 64
	maxFieldBytes  = 1 << 20
)

var (
	ErrNotFound   = db.NotFound("not found")
	ErrComplete   = db.Conflict("import run is already complete")
	ErrNotScanned = db.Conflict("only a finished scan run can start an import")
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
// not (need_redirect). Objects carries the exact mapping for every public
// object class the import knows: entries, categories, tags, authors and
// attachments. Notices are cautions about the whole mapping that an
// administrator should check by hand.
type PermalinkReport struct {
	Kept         int                `json:"kept"`
	NeedRedirect int                `json:"need_redirect"`
	Objects      []PermalinkMapping `json:"objects"`
	Notices      []string           `json:"notices"`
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

// AccountFollowUp is one imported author an administrator must finish by
// hand. WXR authors never carry passwords, so every new author account needs
// a password reset before sign-in.
type AccountFollowUp struct {
	SourceID string `json:"source_id"`
	Login    string `json:"login"`
	Email    string `json:"email"`
	Reason   string `json:"reason"`
}

// MediaItemError is one attachment the import could not copy. Reason is safe
// to show to an administrator; it never carries the remote URL or the lower-
// level error, both of which can hold credentials or internal network detail.
type MediaItemError struct {
	SourceID string `json:"source_id"`
	Reason   string `json:"reason"`
}

// EntryError is one post or page the import refused because its converted
// body or metadata failed Sill's content checks, such as a body over the
// block limit. Reason is the content check's message, safe to show to an
// administrator. The rest of the import carries on without it.
type EntryError struct {
	SourceID string `json:"source_id"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Reason   string `json:"reason"`
}

// MenuError is one navigation menu the import skipped without changing the
// menu already at its Sill location. Reason is safe to show to an
// administrator.
type MenuError struct {
	SourceID string `json:"source_id"`
	Menu     string `json:"menu"`
	Location string `json:"location"`
	Reason   string `json:"reason"`
}

// MenuItemError is one navigation item the import skipped. Reason is safe to
// show to an administrator and never carries the item's target URL.
type MenuItemError struct {
	SourceID string `json:"source_id"`
	Menu     string `json:"menu"`
	Reason   string `json:"reason"`
}

// PermalinkConflict is one old public address the import deliberately did not
// write. It carries enough identity and paths for an administrator to add a
// redirect by hand or correct the export.
type PermalinkConflict struct {
	Kind            string `json:"kind"`
	SourceID        string `json:"source_id"`
	SourcePath      string `json:"source_path"`
	DestinationPath string `json:"destination_path"`
	Reason          string `json:"reason"`
}

// ImportReport is what a finished import wrote. EntriesSkipped counts objects
// the run skipped because their WordPress-ID map row already had a Sill
// target; they are never imported a second time.
type ImportReport struct {
	RedirectsCreated   int                 `json:"redirects_created"`
	RedirectsSkipped   int                 `json:"redirects_skipped"`
	PermalinkConflicts []PermalinkConflict `json:"permalink_conflicts"`
	PermalinkNotices   []string            `json:"permalink_notices"`
	UsersCreated       int                 `json:"users_created"`
	UsersExisting      int                 `json:"users_existing"`
	AccountFollowUp    []AccountFollowUp   `json:"account_follow_up"`
	TermsCreated       int                 `json:"terms_created"`
	TermsSkipped       int                 `json:"terms_skipped"`
	MediaCreated       int                 `json:"media_created"`
	MediaSkipped       int                 `json:"media_skipped"`
	MediaErrors        []MediaItemError    `json:"media_errors"`
	EntriesCreated     int                 `json:"entries_created"`
	EntriesSkipped     int                 `json:"entries_skipped"`
	EntryErrors        []EntryError        `json:"entry_errors,omitempty"`
	MenusCreated       int                 `json:"menus_created"`
	MenusSkipped       int                 `json:"menus_skipped"`
	MenuErrors         []MenuError         `json:"menu_errors"`
	MenuItemsCreated   int                 `json:"menu_items_created"`
	MenuItemsSkipped   int                 `json:"menu_items_skipped"`
	MenuItemErrors     []MenuItemError     `json:"menu_item_errors"`
	ObjectsSkipped     int                 `json:"objects_skipped"`
}

// ObjectIdentity is one stable WordPress object key inside one source. Kind
// is one of post, page, custom_post, media, menu, menu_item, term, author,
// comment or redirect. SourceID is the object's WordPress ID (or login/slug
// when the export carries no numeric ID), or the source path for a redirect.
// Identities are stable across scans of the same file because they come only
// from the file, not from scan order.
type ObjectIdentity struct {
	Kind     string `json:"kind"`
	SourceID string `json:"source_id"`
	Hash     string `json:"hash"`
}

// Checkpoint is the resumable scan or import position exposed with a run.
// OffsetBytes is the scan parser position; ElementsDone is the deterministic
// object position an import resumes from.
type Checkpoint struct {
	Phase        string    `json:"phase"`
	OffsetBytes  int64     `json:"offset_bytes"`
	ElementsDone int       `json:"elements_done"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Run struct {
	ID           uuid.UUID     `json:"id"`
	Mode         string        `json:"mode"`
	ScanRunID    *uuid.UUID    `json:"scan_run_id,omitempty"`
	Source       string        `json:"source"`
	SourceRef    string        `json:"source_ref"`
	Filename     string        `json:"filename"`
	SizeBytes    int64         `json:"size_bytes"`
	SHA256       string        `json:"sha256"`
	Status       string        `json:"status"`
	Report       *Report       `json:"report,omitempty"`
	ImportReport *ImportReport `json:"import_report,omitempty"`
	Error        string        `json:"error"`
	CreatedBy    *uuid.UUID    `json:"created_by"`
	CreatedAt    time.Time     `json:"created_at"`
	StartedAt    *time.Time    `json:"started_at"`
	FinishedAt   *time.Time    `json:"finished_at"`
	Checkpoint   *Checkpoint   `json:"checkpoint,omitempty"`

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

// ExecuteArgs is the River job that imports one scanned WXR file. It is
// unique by run while active for the same reason as the scan job.
type ExecuteArgs struct {
	RunID uuid.UUID `json:"run_id" river:"unique"`
}

func (ExecuteArgs) Kind() string { return "wordpress_import_execute" }

func (ExecuteArgs) InsertOpts() river.InsertOpts {
	return RunArgs{}.InsertOpts()
}

type jobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

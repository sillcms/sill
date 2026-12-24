// Package exports runs admin content exports as River jobs and keeps their
// history. Files are written through a storage driver that must not be served
// publicly: only the admin download route reads them.
package exports

import (
	"context"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/content"
	"gocms/api/internal/db"
	"gocms/api/internal/storage"
)

// FileTTL is how long a finished export can be downloaded.
const FileTTL = 7 * 24 * time.Hour

var (
	ErrNotFound = db.NotFound("not found")
	ErrNotReady = db.Conflict("export is not ready to download")
	ErrExpired  = errors.New("export has expired")
)

// ValidationError is safe to show to API callers.
type ValidationError struct {
	Msg   string
	Field string
}

func (e ValidationError) Error() string { return e.Msg }

// ValidationField names the input field the message belongs to, or "" when no
// single field is known. It marks the error as safe to show to API callers.
func (e ValidationError) ValidationField() string { return e.Field }

// Filters choose the entries an export holds. Empty Types or Langs mean all.
// Trashed entries are never exported. IncludeDrafts also adds private
// entries, which are not public either. IncludeMedia makes the file a zip that
// also holds the media files the exported entries use.
type Filters struct {
	Types         []string `json:"types"`
	Langs         []string `json:"langs"`
	IncludeDrafts bool     `json:"include_drafts"`
	IncludeMedia  bool     `json:"include_media"`
}

type Input struct {
	Format string `json:"format"`
	Filters
}

// Counts are taken when the run is created, before the job starts.
type Counts struct {
	Types     map[string]int `json:"types"`
	Languages map[string]int `json:"languages"`
}

type Run struct {
	ID           uuid.UUID  `json:"id"`
	Format       string     `json:"format"`
	Filters      Filters    `json:"filters"`
	Status       string     `json:"status"`
	Total        int        `json:"total"`
	Counts       Counts     `json:"counts"`
	Progress     int        `json:"progress"`
	SizeBytes    int64      `json:"size_bytes"`
	Error        string     `json:"error"`
	CreatedBy    *uuid.UUID `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
	Downloadable bool       `json:"downloadable"`
	fileKey      string
}

// RunArgs is the River job that writes one export run.
type RunArgs struct {
	RunID uuid.UUID `json:"run_id"`
}

func (RunArgs) Kind() string { return "content_export" }

func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: Queue, MaxAttempts: MaxAttempts}
}

const (
	Queue       = "exports"
	MaxAttempts = 3
	// KeyPrefix is the storage directory export files are written under.
	KeyPrefix = "exports"
)

type jobInserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

type Store struct {
	pool   *pgxpool.Pool
	jobs   jobInserter
	driver storage.Driver
}

func NewStore(pool *pgxpool.Pool, jobs jobInserter, driver storage.Driver) *Store {
	return &Store{pool: pool, jobs: jobs, driver: driver}
}

const cols = `id, format, filters, status, total, counts, progress, size_bytes, error, created_by,
	created_at, started_at, finished_at, expires_at,
	(status = 'succeeded' AND file_key <> '' AND expires_at > now()), file_key`

func scan(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Format, &r.Filters, &r.Status, &r.Total, &r.Counts, &r.Progress, &r.SizeBytes,
		&r.Error, &r.CreatedBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.ExpiresAt, &r.Downloadable, &r.fileKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// List returns runs newest first; limit is clamped to 1..100 (default 50).
func (s *Store) List(ctx context.Context, limit, offset int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 100)
	rows, err := s.pool.Query(ctx, `SELECT `+cols+` FROM export_runs ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`,
		limit, max(offset, 0))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id uuid.UUID) (Run, error) {
	return scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM export_runs WHERE id = $1`, id))
}

// Create counts the matching entries, records the run and queues its job in
// the same transaction. It refuses an export that would be empty.
func (s *Store) Create(ctx context.Context, userID uuid.UUID, in Input) (Run, error) {
	if err := in.validate(); err != nil {
		return Run{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Run, error) {
		if len(in.Langs) > 0 {
			var known int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM languages WHERE code = ANY($1)`, in.Langs).Scan(&known); err != nil {
				return Run{}, err
			}
			if known != len(in.Langs) {
				return Run{}, ValidationError{Msg: "langs must list known languages", Field: "langs"}
			}
		}
		counts, total, err := count(ctx, tx, in.Filters)
		if err != nil {
			return Run{}, err
		}
		if total == 0 {
			return Run{}, ValidationError{Msg: "nothing to export: no entries match these filters"}
		}
		var createdBy *uuid.UUID
		if userID != uuid.Nil {
			createdBy = &userID
		}
		id, err := db.NewID()
		if err != nil {
			return Run{}, err
		}
		r, err := scan(tx.QueryRow(ctx, `INSERT INTO export_runs (id, format, filters, total, counts, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+cols, id, in.Format, in.Filters, total, counts, createdBy))
		if err != nil {
			return Run{}, err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, RunArgs{RunID: r.ID}, nil); err != nil {
			return Run{}, err
		}
		return r, nil
	})
}

// File returns the download name and content type of a run's file: JSON
// lines, WXR, or a zip of either with media files and a manifest.
func (r Run) File() (name, contentType string) {
	name = "export-" + r.CreatedAt.UTC().Format("20060102-150405")
	switch path.Ext(r.fileKey) {
	case ".xml":
		return name + ".xml", "application/xml"
	case ".zip":
		return name + ".zip", "application/zip"
	default:
		return name + ".jsonl", "application/x-ndjson"
	}
}

// Open returns a downloadable run's file. The caller closes the reader.
func (s *Store) Open(ctx context.Context, id uuid.UUID) (Run, io.ReadCloser, error) {
	r, err := s.Get(ctx, id)
	if err != nil {
		return r, nil, err
	}
	if r.Status != "succeeded" {
		return r, nil, ErrNotReady
	}
	if !r.Downloadable {
		return r, nil, ErrExpired
	}
	f, err := s.driver.Open(ctx, r.fileKey)
	if errors.Is(err, storage.ErrNotFound) {
		return r, nil, ErrExpired
	}
	return r, f, err
}

func (in *Input) validate() error {
	switch in.Format {
	case "json", "wxr":
	default:
		return ValidationError{Msg: "format must be json or wxr", Field: "format"}
	}
	if len(in.Langs) > 100 {
		return ValidationError{Msg: "langs must list at most 100 languages", Field: "langs"}
	}
	for _, t := range in.Types {
		if _, ok := content.DeclaredModel().Type(t); !ok {
			return ValidationError{Msg: "types must be one of " + strings.Join(content.DeclaredModel().TypeKeys(), ", "), Field: "types"}
		}
	}
	in.Types = sortedSet(in.Types)
	in.Langs = sortedSet(in.Langs)
	return nil
}

func sortedSet(values []string) []string {
	out := slices.Clone(values)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// matchSQL is the filter count uses; keep must agree with it.
const matchSQL = `status <> 'trash' AND ($1 OR status NOT IN ('draft', 'private'))
	AND (cardinality($2::text[]) = 0 OR type = ANY($2))
	AND (cardinality($3::text[]) = 0 OR lang = ANY($3))`

func count(ctx context.Context, tx pgx.Tx, f Filters) (Counts, int, error) {
	rows, err := tx.Query(ctx, `SELECT type, lang, count(*) FROM entries WHERE `+matchSQL+` GROUP BY type, lang`,
		f.IncludeDrafts, f.Types, f.Langs)
	if err != nil {
		return Counts{}, 0, err
	}
	defer rows.Close()
	counts := Counts{Types: map[string]int{}, Languages: map[string]int{}}
	total := 0
	for rows.Next() {
		var typ, lang string
		var n int
		if err := rows.Scan(&typ, &lang, &n); err != nil {
			return Counts{}, 0, err
		}
		counts.Types[typ] += n
		counts.Languages[lang] += n
		total += n
	}
	return counts, total, rows.Err()
}

func (f Filters) keep(status, typ, lang string) bool {
	return status != "trash" && (f.IncludeDrafts || (status != "draft" && status != "private")) &&
		(len(f.Types) == 0 || slices.Contains(f.Types, typ)) &&
		(len(f.Langs) == 0 || slices.Contains(f.Langs, lang))
}

package exports

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"gocms/api/internal/content"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
)

// Worker writes one export run. A retry rewrites the file under the same key,
// and a run that already succeeded is left alone.
type Worker struct {
	river.WorkerDefaults[RunArgs]
	pool    *pgxpool.Pool
	content *content.Store
	driver  storage.Driver
	siteURL string
}

// NewWorker takes the public site URL, which WXR files use for links and
// absolute media URLs.
func NewWorker(pool *pgxpool.Pool, entries *content.Store, driver storage.Driver, siteURL string) *Worker {
	return &Worker{pool: pool, content: entries, driver: driver, siteURL: strings.TrimRight(siteURL, "/")}
}

func (w *Worker) Timeout(*river.Job[RunArgs]) time.Duration { return 30 * time.Minute }

// stageError carries the failure reason shown to admins; River keeps the cause
// in the job's errors.
type stageError struct {
	reason string
	err    error
}

func (e stageError) Error() string { return e.reason + ": " + e.err.Error() }
func (e stageError) Unwrap() error { return e.err }

func (w *Worker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	var format string
	var f Filters
	err := w.pool.QueryRow(ctx, `UPDATE export_runs
		SET status = 'running', started_at = coalesce(started_at, now()), progress = 0
		WHERE id = $1 AND status <> 'succeeded'
		RETURNING format, filters`, job.Args.RunID).Scan(&format, &f)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	key, size, written, err := w.write(ctx, job.Args.RunID.String(), format, f, func(n int) error {
		_, err := w.pool.Exec(ctx, `UPDATE export_runs SET progress = $2 WHERE id = $1`, job.Args.RunID, n)
		return err
	})
	if err != nil {
		return w.fail(ctx, job, "", err)
	}
	_, err = w.pool.Exec(ctx, `UPDATE export_runs
		SET status = 'succeeded', progress = $2, file_key = $3, size_bytes = $4, error = '',
			finished_at = now(), expires_at = now() + make_interval(secs => $5)
		WHERE id = $1`, job.Args.RunID, written, key, size, FileTTL.Seconds())
	if err != nil {
		return w.fail(ctx, job, key, stageError{"could not record the finished export", err})
	}
	return nil
}

func (w *Worker) write(ctx context.Context, id, format string, f Filters, progress func(int) error) (string, int64, int, error) {
	tmp, err := os.CreateTemp("", "export-*")
	if err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	keep := func(e content.Entry) bool { return f.keep(e.Status, e.Type, e.Lang) }
	ext, contentType := ".jsonl", "application/x-ndjson"
	var written int
	switch {
	case format == "wxr":
		ext, contentType = ".xml", "application/xml"
		written, err = w.writeWXR(ctx, tmp, f.IncludeMedia, keep, progress)
	case f.IncludeMedia:
		ext, contentType = ".zip", "application/zip"
		written, err = w.writeZip(ctx, tmp, keep, progress)
	default:
		written, err = w.content.ExportJSONL(ctx, "", tmp, keep, progress)
	}
	if err != nil {
		return "", 0, 0, stageError{"could not read entries", err}
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", 0, 0, stageError{"could not prepare the export file", err}
	}
	key := KeyPrefix + "/" + id + ext
	if err := w.driver.Put(ctx, key, tmp, size, contentType); err != nil {
		return "", 0, 0, stageError{"could not store the export file", err}
	}
	return key, size, written, nil
}

// writeZip keeps entries.jsonl in the format `sill entries import` reads, so
// media records go in a file of their own.
func (w *Worker) writeZip(ctx context.Context, out io.Writer, keep func(content.Entry) bool, progress func(int) error) (int, error) {
	zw := zip.NewWriter(out)
	entries, err := zw.Create("entries.jsonl")
	if err != nil {
		return 0, err
	}
	written, err := w.content.ExportJSONL(ctx, "", entries, keep, progress)
	if err != nil {
		return 0, err
	}
	mediaFile, err := zw.Create("media.jsonl")
	if err != nil {
		return 0, err
	}
	encoder := json.NewEncoder(mediaFile)
	if err := w.eachMedia(ctx, func(m media.Item) error { return encoder.Encode(m) }); err != nil {
		return 0, err
	}
	return written, zw.Close()
}

// writeWXR numbers media first, so an entry's cover can point at its
// attachment's post id.
func (w *Worker) writeWXR(ctx context.Context, out io.Writer, withMedia bool, keep func(content.Entry) bool, progress func(int) error) (int, error) {
	bw := bufio.NewWriter(out)
	if _, err := bw.WriteString(wxrHeader(w.siteURL)); err != nil {
		return 0, err
	}
	postID := 0
	mediaIDs := map[uuid.UUID]int{}
	if withMedia {
		err := w.eachMedia(ctx, func(m media.Item) error {
			postID++
			mediaIDs[m.ID] = postID
			_, err := bw.WriteString(wxrAttachment(m, postID, w.siteURL))
			return err
		})
		if err != nil {
			return 0, err
		}
	}
	written := 0
	for after := uuid.Nil; ; {
		batch, err := w.content.ExportPage(ctx, "", after, 100)
		if err != nil {
			return written, err
		}
		for _, e := range batch {
			if !keep(e) {
				continue
			}
			postID++
			if _, err := bw.WriteString(wxrEntry(e, postID, mediaIDs, w.siteURL)); err != nil {
				return written, err
			}
			written++
		}
		if err := progress(written); err != nil {
			return written, err
		}
		if len(batch) < 100 {
			break
		}
		after = batch[len(batch)-1].ID
	}
	if _, err := bw.WriteString(wxrFooter); err != nil {
		return written, err
	}
	return written, bw.Flush()
}

// eachMedia calls fn for every live media item, oldest first.
func (w *Worker) eachMedia(ctx context.Context, fn func(media.Item) error) error {
	rows, err := w.pool.Query(ctx, `SELECT id, storage_key, filename, mime, size, width, height, alt, caption, sha256,
		uploaded_by, created_at, folder_id FROM media WHERE status = 'live' ORDER BY created_at, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m media.Item
		if err := rows.Scan(&m.ID, &m.StorageKey, &m.Filename, &m.MIME, &m.Size, &m.Width, &m.Height, &m.Alt, &m.Caption,
			&m.SHA256, &m.UploadedBy, &m.CreatedAt, &m.FolderID); err != nil {
			return err
		}
		m.URL = "/media/" + m.StorageKey
		if err := fn(m); err != nil {
			return err
		}
	}
	return rows.Err()
}

// fail records the reason and returns err so River retries; after the last
// attempt the run is marked failed. A file already written under key is
// recorded as expired, so the cleanup job deletes it once the run fails or a
// retry replaces it.
func (w *Worker) fail(ctx context.Context, job *river.Job[RunArgs], key string, err error) error {
	reason := "export failed"
	if se, ok := errors.AsType[stageError](err); ok {
		reason = se.reason
	}
	status, finished := "queued", false
	if job.Attempt >= job.MaxAttempts {
		status, finished = "failed", true
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, uerr := w.pool.Exec(ctx, `UPDATE export_runs
		SET status = $2, error = $3, finished_at = CASE WHEN $4 THEN now() END,
			file_key = CASE WHEN $5 <> '' THEN $5 ELSE file_key END,
			expires_at = CASE WHEN $5 <> '' THEN now() ELSE expires_at END
		WHERE id = $1`, job.Args.RunID, status, reason, finished, key); uerr != nil {
		return fmt.Errorf("record export failure: %w (after %w)", uerr, err)
	}
	return err
}

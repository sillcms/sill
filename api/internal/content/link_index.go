package content

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"gocms/api/internal/db"
)

// linkIndexBatch is how many entries IndexLinks holds locked at a time.
const linkIndexBatch = 100

type LinkIndexArgs struct{}

func (LinkIndexArgs) Kind() string { return "index_entry_links" }

func (LinkIndexArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
			rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
			rivertype.JobStateRunning, rivertype.JobStateScheduled,
		}},
	}
}

// LinkIndexWorker runs IndexLinks.
type LinkIndexWorker struct {
	river.WorkerDefaults[LinkIndexArgs]
	store *Store
}

func NewLinkIndexWorker(store *Store) *LinkIndexWorker {
	return &LinkIndexWorker{store: store}
}

func (w *LinkIndexWorker) Timeout(*river.Job[LinkIndexArgs]) time.Duration { return 30 * time.Minute }

func (w *LinkIndexWorker) Work(ctx context.Context, _ *river.Job[LinkIndexArgs]) error {
	return w.store.IndexLinks(ctx)
}

// LinkIndexPeriodicJob starts the index when the server does. Once it is
// complete, a run reads one row.
func LinkIndexPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour), func() (river.JobArgs, *river.InsertOpts) {
		return LinkIndexArgs{}, nil
	}, &river.PeriodicJobOpts{RunOnStart: true})
}

// IndexLinks puts the links of the entries saved before the index existed in
// it. Later saves index themselves, in triggers. It commits a batch of entries
// at a time and continues after the last one when it is run again.
func (s *Store) IndexLinks(ctx context.Context) error {
	if done, err := linksIndexed(s.reads(ctx)); err != nil || done {
		return err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO entry_link_index DEFAULT VALUES ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	for {
		done, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (bool, error) { return indexLinksTx(ctx, tx) })
		if err != nil {
			return fmt.Errorf("index entry links: %w", err)
		}
		if done {
			slog.InfoContext(ctx, "entry links indexed", "event", "content.entry_links_indexed")
			return nil
		}
	}
}

// indexLinksTx indexes one batch and reports whether none was left. The locks
// keep a save of these entries waiting, so the index never gets an older body
// than the one stored.
func indexLinksTx(ctx context.Context, tx pgx.Tx) (bool, error) {
	var after uuid.UUID
	err := tx.QueryRow(ctx, `SELECT after_id FROM entry_link_index WHERE done_at IS NULL FOR UPDATE`).Scan(&after)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil // Another server finished it.
	}
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM entries WHERE id > $1 ORDER BY id LIMIT $2 FOR NO KEY UPDATE`, after, linkIndexBatch)
	if err != nil {
		return false, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		_, err := tx.Exec(ctx, `UPDATE entry_link_index SET done_at = now()`)
		return true, err
	}
	for _, refresh := range []string{
		`SELECT entry_links_refresh(id, false, body) FROM entries WHERE id = ANY($1)`,
		`SELECT entry_links_refresh(entry_id, true, body) FROM entry_drafts WHERE entry_id = ANY($1)`,
	} {
		if _, err := tx.Exec(ctx, refresh, ids); err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE entry_link_index SET after_id = $1`, ids[len(ids)-1])
	return false, err
}

// linksIndexed reports whether every entry is in the link index.
func linksIndexed(read linkRead) (bool, error) {
	var done bool
	err := read(func(rows pgx.Rows, err error) error {
		if err != nil {
			return err
		}
		done, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
		return err
	}, `SELECT EXISTS (SELECT 1 FROM entry_link_index WHERE done_at IS NOT NULL)`)
	return done, err
}

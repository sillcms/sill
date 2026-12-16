package content

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// Review thread states an admin read reports. Only open and resolved are
// stored; the other two describe an open thread whose anchor no longer matches
// the current draft.
const (
	ThreadOpen        = "open"
	ThreadResolved    = "resolved"
	ThreadTextChanged = "text_changed"
	ThreadOutdated    = "outdated"
)

// MaxReviewComment is the longest review comment or anchor quote accepted, in
// characters.
const MaxReviewComment = 5000

// MaxAnchorBlockID is the longest anchor block key accepted, in characters.
const MaxAnchorBlockID = 200

// MaxThreadComments is how many of a thread's newest comments a read returns.
const MaxThreadComments = 100

// ErrThreadNotFound is returned when a review thread does not exist on the
// entry named in the request.
var ErrThreadNotFound = db.NotFound("review thread not found")

// ThreadAnchor places a thread in an entry's body: the _key of a body block,
// the quoted text and its offsets within that block's text, as the editor
// counted them.
type ThreadAnchor struct {
	BlockID string `json:"block_id"`
	Quote   string `json:"quote"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
}

// ReviewComment is one comment in a review thread.
type ReviewComment struct {
	ID         uuid.UUID  `json:"id"`
	AuthorID   *uuid.UUID `json:"author_id"`
	AuthorName *string    `json:"author_name"`
	Body       string     `json:"body"`
	CreatedAt  time.Time  `json:"created_at"`
}

// ReviewThread is a comment thread anchored to text in an entry, with its
// comments oldest first.
type ReviewThread struct {
	ID            uuid.UUID    `json:"id"`
	EntryID       uuid.UUID    `json:"entry_id"`
	Anchor        ThreadAnchor `json:"anchor"`
	State         string       `json:"state"`
	CreatedBy     *uuid.UUID   `json:"created_by"`
	CreatedByName *string      `json:"created_by_name"`
	CreatedAt     time.Time    `json:"created_at"`
	ResolvedBy    *uuid.UUID   `json:"resolved_by"`
	ResolvedAt    *time.Time   `json:"resolved_at"`
	// CommentCount counts all the thread's comments; Comments holds at most
	// the newest MaxThreadComments of them.
	CommentCount int             `json:"comment_count"`
	Comments     []ReviewComment `json:"comments"`
}

// ThreadAnchorInput is ThreadAnchor as a request sends it. The offsets are
// pointers so that a missing one is refused rather than read as zero.
type ThreadAnchorInput struct {
	BlockID string `json:"block_id"`
	Quote   string `json:"quote"`
	Start   *int64 `json:"start"`
	End     *int64 `json:"end"`
}

// ReviewThreadInput opens a thread: its anchor and first comment.
type ReviewThreadInput struct {
	Anchor ThreadAnchorInput `json:"anchor"`
	Body   string            `json:"body"`
}

func commentBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	switch {
	case body == "":
		return "", ValidationError{Msg: "body is required", Field: "body"}
	case utf8.RuneCountInString(body) > MaxReviewComment:
		return "", ValidationError{Msg: fmt.Sprintf("body must be at most %d characters", MaxReviewComment), Field: "body"}
	case !validText(body):
		return "", ValidationError{Msg: "body must be valid text", Field: "body"}
	}
	return body, nil
}

// anchor checks the input and returns the anchor to store. The offsets must
// fit the integer columns they are stored in.
func (a ThreadAnchorInput) anchor() (ThreadAnchor, error) {
	switch {
	case strings.TrimSpace(a.BlockID) == "" || !validText(a.BlockID):
		return ThreadAnchor{}, ValidationError{Msg: "anchor.block_id is required", Field: "anchor.block_id"}
	case utf8.RuneCountInString(a.BlockID) > MaxAnchorBlockID:
		return ThreadAnchor{}, ValidationError{Msg: fmt.Sprintf("anchor.block_id must be at most %d characters", MaxAnchorBlockID), Field: "anchor.block_id"}
	case a.Quote == "":
		return ThreadAnchor{}, ValidationError{Msg: "anchor.quote is required", Field: "anchor.quote"}
	case utf8.RuneCountInString(a.Quote) > MaxReviewComment || !validText(a.Quote):
		return ThreadAnchor{}, ValidationError{Msg: fmt.Sprintf("anchor.quote must be valid text of at most %d characters", MaxReviewComment), Field: "anchor.quote"}
	case a.Start == nil:
		return ThreadAnchor{}, ValidationError{Msg: "anchor.start is required", Field: "anchor.start"}
	case a.End == nil:
		return ThreadAnchor{}, ValidationError{Msg: "anchor.end is required", Field: "anchor.end"}
	case *a.Start < 0 || *a.End < *a.Start || *a.End > math.MaxInt32:
		return ThreadAnchor{}, ValidationError{Msg: fmt.Sprintf("anchor offsets need 0 <= start <= end <= %d", math.MaxInt32), Field: "anchor.start"}
	}
	return ThreadAnchor{BlockID: a.BlockID, Quote: a.Quote, Start: int(*a.Start), End: int(*a.End)}, nil
}

// threadEntry is the entry a thread operation acts on, with the body of its
// working draft when it has one.
type threadEntry struct {
	authorID *uuid.UUID
	status   string
	body     []byte
}

func threadEntryTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (threadEntry, error) {
	var e threadEntry
	err := tx.QueryRow(ctx, `SELECT e.author_id, e.status, coalesce(d.body, e.body)
		FROM entries e LEFT JOIN entry_drafts d ON d.entry_id = e.id WHERE e.id = $1`, entryID).
		Scan(&e.authorID, &e.status, &e.body)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// blockTexts maps each body block's _key to its text: the concatenated text
// of its spans. A block without spans maps to "".
func blockTexts(body []byte) map[string]string {
	var blocks []struct {
		Key      string `json:"_key"`
		Children []struct {
			Text string `json:"text"`
		} `json:"children"`
	}
	// A body that does not decode has no blocks to match, so every thread
	// reads as outdated rather than failing the list.
	_ = json.Unmarshal(body, &blocks)
	texts := make(map[string]string, len(blocks))
	for _, b := range blocks {
		if b.Key == "" {
			continue
		}
		var sb strings.Builder
		for _, c := range b.Children {
			sb.WriteString(c.Text)
		}
		texts[b.Key] = sb.String()
	}
	return texts
}

// threadState is the state an admin read reports. The quote is looked for
// anywhere in the block, so edits elsewhere in it that shift the offsets do
// not mark the thread as changed.
func threadState(stored string, a ThreadAnchor, texts map[string]string) string {
	if stored == ThreadResolved {
		return stored
	}
	text, ok := texts[a.BlockID]
	switch {
	case !ok:
		return ThreadOutdated
	case !strings.Contains(text, a.Quote):
		return ThreadTextChanged
	}
	return stored
}

const threadCols = `t.id, t.entry_id, t.anchor_block, t.anchor_quote, t.anchor_start, t.anchor_end, t.state,
	t.created_by, u.name, t.created_at, t.resolved_by, t.resolved_at`

// threadsTx reads the entry's threads oldest first, or only threadID when it
// is set, with their comments and derived states.
func threadsTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, body []byte, threadID *uuid.UUID, limit, offset int) ([]ReviewThread, error) {
	rows, err := tx.Query(ctx, `SELECT `+threadCols+` FROM review_threads t LEFT JOIN users u ON u.id = t.created_by
		WHERE t.entry_id = $1 AND ($2::uuid IS NULL OR t.id = $2)
		ORDER BY t.created_at, t.id LIMIT $3 OFFSET $4`, entryID, threadID, limit, offset)
	if err != nil {
		return nil, err
	}
	threads, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ReviewThread, error) {
		var t ReviewThread
		err := r.Scan(&t.ID, &t.EntryID, &t.Anchor.BlockID, &t.Anchor.Quote, &t.Anchor.Start, &t.Anchor.End, &t.State,
			&t.CreatedBy, &t.CreatedByName, &t.CreatedAt, &t.ResolvedBy, &t.ResolvedAt)
		t.Comments = []ReviewComment{}
		return t, err
	})
	if err != nil || len(threads) == 0 {
		return threads, err
	}
	ids := make([]uuid.UUID, len(threads))
	at := make(map[uuid.UUID]int, len(threads))
	texts := blockTexts(body)
	for i := range threads {
		ids[i] = threads[i].ID
		at[threads[i].ID] = i
		threads[i].State = threadState(threads[i].State, threads[i].Anchor, texts)
	}
	// Each thread keeps only its newest MaxThreadComments comments, so one
	// long thread cannot make the response unbounded.
	rows, err = tx.Query(ctx, `SELECT c.thread_id, c.total, c.id, c.author_id, u.name, c.body, c.created_at
		FROM (SELECT *, count(*) OVER w AS total, row_number() OVER (w ORDER BY created_at DESC, id DESC) AS n
			FROM review_comments WHERE thread_id = ANY($1) WINDOW w AS (PARTITION BY thread_id)) c
		LEFT JOIN users u ON u.id = c.author_id
		WHERE c.n <= $2 ORDER BY c.created_at, c.id`, ids, MaxThreadComments)
	if err != nil {
		return nil, err
	}
	type threadComment struct {
		threadID uuid.UUID
		total    int
		ReviewComment
	}
	comments, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (threadComment, error) {
		var c threadComment
		err := r.Scan(&c.threadID, &c.total, &c.ID, &c.AuthorID, &c.AuthorName, &c.Body, &c.CreatedAt)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	for _, c := range comments {
		i := at[c.threadID]
		threads[i].CommentCount = c.total
		threads[i].Comments = append(threads[i].Comments, c.ReviewComment)
	}
	return threads, nil
}

func threadTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, body []byte, threadID uuid.UUID) (ReviewThread, error) {
	list, err := threadsTx(ctx, tx, entryID, body, &threadID, 1, 0)
	if err != nil {
		return ReviewThread{}, err
	}
	if len(list) == 0 {
		return ReviewThread{}, ErrThreadNotFound
	}
	return list[0], nil
}

// ReviewThreads lists the entry's review threads oldest first. u must be able
// to see the entry, or it gets ErrForbidden.
func (s *Store) ReviewThreads(ctx context.Context, entryID uuid.UUID, u *auth.User, limit, offset int) ([]ReviewThread, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) ([]ReviewThread, error) {
		e, err := threadEntryTx(ctx, tx, entryID)
		if err != nil {
			return nil, err
		}
		if !auth.CanAccessEntry(u, e.authorID) {
			return nil, ErrForbidden
		}
		return threadsTx(ctx, tx, entryID, e.body, nil, limit, offset)
	})
}

// editThreadTx runs apply for a user who may edit the entry and returns the
// thread it names afterwards. It returns ErrForbidden for any other user.
func (s *Store) editThreadTx(ctx context.Context, entryID uuid.UUID, u *auth.User, apply func(pgx.Tx) (uuid.UUID, error)) (ReviewThread, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (ReviewThread, error) {
		e, err := threadEntryTx(ctx, tx, entryID)
		if err != nil {
			return ReviewThread{}, err
		}
		if !auth.CanEditEntry(u, e.authorID, e.status) {
			return ReviewThread{}, ErrForbidden
		}
		threadID, err := apply(tx)
		if err != nil {
			return ReviewThread{}, err
		}
		t, err := threadTx(ctx, tx, entryID, e.body, threadID)
		if err != nil {
			return ReviewThread{}, err
		}
		return t, publishReviewChangedTx(ctx, tx, entryID, e.authorID, u)
	})
}

// CreateReviewThread opens a thread on the entry with its first comment. u
// must be able to edit the entry. A bad anchor or body is a ValidationError
// and stores nothing.
func (s *Store) CreateReviewThread(ctx context.Context, entryID uuid.UUID, in ReviewThreadInput, u *auth.User) (ReviewThread, error) {
	a, err := in.Anchor.anchor()
	if err != nil {
		return ReviewThread{}, err
	}
	body, err := commentBody(in.Body)
	if err != nil {
		return ReviewThread{}, err
	}
	return s.editThreadTx(ctx, entryID, u, func(tx pgx.Tx) (uuid.UUID, error) {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO review_threads (entry_id, anchor_block, anchor_quote, anchor_start, anchor_end, created_by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`, entryID, a.BlockID, a.Quote, a.Start, a.End, u.ID).Scan(&id); err != nil {
			return id, err
		}
		_, err := tx.Exec(ctx, `INSERT INTO review_comments (thread_id, author_id, body) VALUES ($1, $2, $3)`, id, u.ID, body)
		return id, err
	})
}

// ReplyToReviewThread adds a comment to a thread on the entry. Errors are as
// for CreateReviewThread, plus ErrThreadNotFound.
func (s *Store) ReplyToReviewThread(ctx context.Context, entryID, threadID uuid.UUID, body string, u *auth.User) (ReviewThread, error) {
	body, err := commentBody(body)
	if err != nil {
		return ReviewThread{}, err
	}
	return s.editThreadTx(ctx, entryID, u, func(tx pgx.Tx) (uuid.UUID, error) {
		tag, err := tx.Exec(ctx, `INSERT INTO review_comments (thread_id, author_id, body)
			SELECT id, $3, $4 FROM review_threads WHERE id = $1 AND entry_id = $2`, threadID, entryID, u.ID, body)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrThreadNotFound
		}
		return threadID, err
	})
}

// SetReviewThreadResolved resolves the thread, recording u as who resolved
// it, or reopens it when resolved is false. u must be able to edit the entry.
func (s *Store) SetReviewThreadResolved(ctx context.Context, entryID, threadID uuid.UUID, resolved bool, u *auth.User) (ReviewThread, error) {
	return s.editThreadTx(ctx, entryID, u, func(tx pgx.Tx) (uuid.UUID, error) {
		q := `UPDATE review_threads SET state = 'open', resolved_by = NULL, resolved_at = NULL WHERE id = $1 AND entry_id = $2`
		args := []any{threadID, entryID}
		if resolved {
			q = `UPDATE review_threads SET state = 'resolved', resolved_by = $3, resolved_at = now() WHERE id = $1 AND entry_id = $2`
			args = append(args, u.ID)
		}
		tag, err := tx.Exec(ctx, q, args...)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrThreadNotFound
		}
		return threadID, err
	})
}

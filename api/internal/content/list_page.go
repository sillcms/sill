package content

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// listWhere is every admin list filter except status ($4) and the chosen
// author ($9), which ListPage counts by. Its parameters are ListFilter.args.
const listWhere = `($1::uuid IS NULL OR author_id = $1)
	AND ($2 = '' OR type = $2) AND ($3 = '' OR lang = $3)
	AND ($5 = '' OR title ILIKE $5 OR slug ILIKE $5)
	AND ($6::uuid IS NULL OR translation_group = $6)
	AND ($7::boolean IS NULL OR EXISTS (SELECT 1 FROM entry_drafts d
		WHERE d.entry_id = entries.id AND d.publish_at IS NOT NULL) = $7)
	AND ($8::uuid IS NULL OR EXISTS (SELECT 1 FROM entry_assignments a
		WHERE a.entry_id = entries.id AND (a.editor_id = $8 OR a.reviewer_id = $8)))
	AND ($10::uuid IS NULL OR EXISTS (SELECT 1 FROM entry_terms et
		WHERE et.entry_id = entries.id AND et.term_id = $10))
	AND ($11::timestamptz IS NULL OR updated_at >= $11)
	AND ($12::timestamptz IS NULL OR updated_at < $12)
	AND ($13::timestamptz IS NULL OR (coalesce(published_at, publish_at) >= $13
		AND coalesce(published_at, publish_at) < $14))`

// ListSorts are the sort values an admin entry list accepts; a leading - sorts
// newest or last first. publish_date is the published date, or the scheduled
// one for an entry not yet published.
var ListSorts = []string{"-updated_at", "updated_at", "-created_at", "created_at", "title", "-title", "-publish_date", "publish_date"}

// listOrders maps each sort value to its fixed ORDER BY clause, so no input
// ever reaches the SQL text.
var listOrders = map[string]string{
	"":              "updated_at DESC, id",
	"-updated_at":   "updated_at DESC, id",
	"updated_at":    "updated_at, id",
	"-created_at":   "created_at DESC, id",
	"created_at":    "created_at, id",
	"title":         "title, id",
	"-title":        "title DESC, id",
	"-publish_date": "coalesce(published_at, publish_at) DESC NULLS LAST, id",
	"publish_date":  "coalesce(published_at, publish_at) NULLS LAST, id",
}

func (f ListFilter) args() []any {
	pattern := ""
	if f.Q != "" {
		pattern = "%" + likeEscaper.Replace(f.Q) + "%"
	}
	var monthEnd *time.Time
	if f.PublishMonth != nil {
		end := f.PublishMonth.AddDate(0, 1, 0)
		monthEnd = &end
	}
	return []any{f.AuthorID, f.Type, f.Lang, f.Status, pattern, f.TranslationGroup, f.ScheduledChange, f.Assignee,
		f.Author, f.Tag, f.UpdatedFrom, f.UpdatedTo, f.PublishMonth, monthEnd}
}

// AuthorCount is how many listed entries one author has. ID is nil for
// entries whose author was deleted.
type AuthorCount struct {
	ID    *uuid.UUID `json:"id"`
	Name  string     `json:"name"`
	Count int64      `json:"count"`
}

// EntryPage is one page of an admin entry list with the counts its filter
// controls need. StatusCounts ignores the status filter and AuthorCounts the
// author filter, so each shows what choosing another value would list.
type EntryPage struct {
	Data         []Entry          `json:"data"`
	Total        int64            `json:"total"`
	StatusCounts map[string]int64 `json:"status_counts"`
	AuthorCounts []AuthorCount    `json:"author_counts"`
}

// ListPage is ListAll with the total, the status and author counts, and each
// entry's author name and tags.
func (s *Store) ListPage(ctx context.Context, f ListFilter) (EntryPage, error) {
	list, err := s.ListAll(ctx, f)
	if err != nil {
		return EntryPage{}, err
	}
	page := EntryPage{Data: list, StatusCounts: make(map[string]int64, len(statuses)), AuthorCounts: []AuthorCount{}}
	for status := range statuses {
		page.StatusCounts[status] = 0
	}
	rows, err := s.pool.Query(ctx, `WITH base AS MATERIALIZED (
			SELECT status, author_id, ($4 = '' OR status = $4) AS status_ok, ($9::uuid IS NULL OR author_id = $9) AS author_ok
			FROM entries WHERE `+listWhere+`)
		SELECT status AS stage, NULL::uuid AS author, ''::text AS name, count(*) AS n FROM base WHERE author_ok GROUP BY status
		UNION ALL
		SELECT NULL, b.author_id, coalesce(nullif(u.display_name, ''), u.name, ''), count(*)
		FROM base b LEFT JOIN users u ON u.id = b.author_id
		WHERE b.status_ok GROUP BY b.author_id, u.display_name, u.name
		ORDER BY n DESC, name`, f.args()...)
	if err != nil {
		return EntryPage{}, err
	}
	names := map[uuid.UUID]string{}
	for rows.Next() {
		var stage *string
		var a AuthorCount
		if err := rows.Scan(&stage, &a.ID, &a.Name, &a.Count); err != nil {
			rows.Close()
			return EntryPage{}, err
		}
		if stage != nil {
			page.StatusCounts[*stage] = a.Count
			if f.Status == "" || f.Status == *stage {
				page.Total += a.Count
			}
			continue
		}
		page.AuthorCounts = append(page.AuthorCounts, a)
		if a.ID != nil {
			names[*a.ID] = a.Name
		}
	}
	if err := rows.Err(); err != nil {
		return EntryPage{}, err
	}
	// Every listed entry passes both filters, so its author is among the counts.
	for i, e := range page.Data {
		if e.AuthorID != nil {
			page.Data[i].AuthorName = names[*e.AuthorID]
		}
	}
	return page, s.entryTags(ctx, page.Data)
}

// entryTags copies each entry's tags into list, in name order.
func (s *Store) entryTags(ctx context.Context, list []Entry) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(list))
	at := make(map[uuid.UUID]int, len(list))
	for i, e := range list {
		ids[i] = e.ID
		at[e.ID] = i
	}
	rows, err := s.pool.Query(ctx, `SELECT et.entry_id, t.id, t.taxonomy, t.slug, t.name
		FROM entry_terms et JOIN terms t ON t.id = et.term_id
		WHERE et.entry_id = ANY($1) AND t.taxonomy = 'tag' ORDER BY t.name, t.id`, ids)
	if err != nil {
		return err
	}
	var entryID uuid.UUID
	var t TermSummary
	_, err = pgx.ForEachRow(rows, []any{&entryID, &t.ID, &t.Taxonomy, &t.Slug, &t.Name}, func() error {
		i := at[entryID]
		list[i].Tags = append(list[i].Tags, t)
		return nil
	})
	return err
}

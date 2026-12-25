package content

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/db"
	"gocms/api/internal/redirects"
)

// listWhere is every admin list filter except status ($4), the chosen author
// ($9) and the tag ($10), which ListPage counts by. Its parameters are
// ListFilter.args.
const listWhere = `($1::uuid IS NULL OR author_id = $1)
	AND ($2 = '' OR type = $2) AND ($3 = '' OR lang = $3)
	AND ($5 = '' OR title ILIKE $5 OR slug ILIKE $5)
	AND ($6::uuid IS NULL OR translation_group = $6)
	AND ($7::boolean IS NULL OR EXISTS (SELECT 1 FROM entry_drafts d
		WHERE d.entry_id = entries.id AND d.publish_at IS NOT NULL) = $7)
	AND ($8::uuid IS NULL OR EXISTS (SELECT 1 FROM entry_assignments a
		WHERE a.entry_id = entries.id AND (a.editor_id = $8 OR a.reviewer_id = $8)))
	AND ($11::timestamptz IS NULL OR updated_at >= $11)
	AND ($12::timestamptz IS NULL OR updated_at < $12)
	AND ($13::timestamptz IS NULL OR (coalesce(published_at, publish_at) >= $13
		AND coalesce(published_at, publish_at) < $14))
	AND ($15::boolean IS NULL OR (body @> '[{"_type":"importedHtml"}]') = $15)
	AND ($16 = '' OR ` + reviewStateSQL + ` = $16)
	AND ($17::timestamptz IS NULL OR (status = 'scheduled' AND publish_at BETWEEN $17 AND $18)
		OR (status IN ('published', 'private') AND EXISTS (SELECT 1 FROM entry_drafts d
			WHERE d.entry_id = entries.id AND d.publish_at BETWEEN $17 AND $18)))
	AND ($20::boolean IS NULL OR (status = 'trash') = $20)`

// listTagged is the tag filter ($10). A term of a declared taxonomy finds
// nothing: this list neither filters by those nor checks that one covers the
// entry's type.
const listTagged = `($10::uuid IS NULL OR EXISTS (SELECT 1 FROM entry_terms et
	JOIN terms t ON t.id = et.term_id AND t.taxonomy IN ('category', 'tag')
	WHERE et.entry_id = entries.id AND et.term_id = $10))`

// listCategorized is the category filter ($19). Only a category term
// matches, so a tag id given as the category finds nothing.
const listCategorized = `($19::uuid IS NULL OR EXISTS (SELECT 1 FROM entry_terms et
	JOIN terms t ON t.id = et.term_id AND t.taxonomy = 'category'
	WHERE et.entry_id = entries.id AND et.term_id = $19))`

// listMatches is every filter of an admin entry list.
const listMatches = listWhere + ` AND ($4 = '' OR status = $4) AND ($9::uuid IS NULL OR author_id = $9) AND ` + listTagged + ` AND ` + listCategorized

// listAfter keeps the rows behind a cursor ($21, $22) in the order newestCreated.
const listAfter = `($21::timestamptz IS NULL OR created_at < $21 OR (created_at = $21 AND id > $22::uuid))`

// newestCreated is the sort that lists by cursor: no edit moves an entry in it,
// so none is listed twice or left out while a client reads page after page.
const newestCreated = "-created_at"

// maxTagCounts caps EntryPage.TagCounts: a site can have thousands of tags.
const maxTagCounts = 100

// ListSorts are the sort values every admin entry list accepts; a leading - sorts
// newest or last first. publish_date is the published date, or the scheduled
// one for an entry not yet published. scheduled_at is the instant an entry
// will next go live: a live entry's scheduled change, else its own schedule.
var ListSorts = []string{"-updated_at", "updated_at", "-created_at", "created_at", "title", "-title", "-publish_date", "publish_date", "scheduled_at"}

// scheduledAtSQL is the effective scheduled instant: the working draft's
// publish_at for a live entry, the entry's own publish_at otherwise.
const scheduledAtSQL = `CASE WHEN status IN ('published', 'private')
	THEN (SELECT d.publish_at FROM entry_drafts d WHERE d.entry_id = entries.id) ELSE publish_at END`

// listOrders maps each sort value to its fixed ORDER BY clause, so no input
// ever reaches the SQL text.
var listOrders = map[string]string{
	"":              "updated_at DESC, id",
	"-updated_at":   "updated_at DESC, id",
	"updated_at":    "updated_at, id",
	newestCreated:   "created_at DESC, id",
	"created_at":    "created_at, id",
	"title":         "title, id",
	"-title":        "title DESC, id",
	"-publish_date": "coalesce(published_at, publish_at) DESC NULLS LAST, id",
	"publish_date":  "coalesce(published_at, publish_at) NULLS LAST, id",
	"scheduled_at":  scheduledAtSQL + " NULLS LAST, id",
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
		f.Author, f.Tag, f.UpdatedFrom, f.UpdatedTo, f.PublishMonth, monthEnd, f.ImportedHTML, f.ReviewState,
		f.PublishFrom, f.PublishTo, f.Category, f.InTrash}
}

// AuthorCount is how many listed entries one author has. ID is nil for
// entries whose author was deleted.
type AuthorCount struct {
	ID    *uuid.UUID `json:"id"`
	Name  string     `json:"name"`
	Count int64      `json:"count"`
}

// TagCount is how many listed entries carry one tag.
type TagCount struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Count int64     `json:"count"`
}

// UpdatedBy names the user behind a change to an entry. Agent, the API token
// or OAuth app they used, is set only on an entry's updated_by and is empty for
// a change made in the admin. ID is nil once the user is deleted.
type UpdatedBy struct {
	ID        *uuid.UUID `json:"id"`
	Name      string     `json:"name"`
	Agent     string     `json:"agent,omitempty"`
	AvatarURL *string    `json:"avatar_url,omitempty"`
	// Impersonator is the administrator who made the change while viewing
	// the admin as this user; the entry audit fields set it.
	Impersonator *Impersonator `json:"impersonator,omitempty"`
}

// Impersonator is the administrator behind a change made while viewing the
// admin as another user.
type Impersonator struct {
	ID   *uuid.UUID `json:"id"`
	Name string     `json:"name"`
}

// EntryPage is one page of an admin entry list with the counts its filter
// controls need. StatusCounts ignores the status filter, AuthorCounts the
// author filter and TagCounts the tag filter, so each shows what choosing
// another value would list. TagCounts holds the 100 most used tags.
type EntryPage struct {
	Data         []Entry          `json:"data"`
	Total        int64            `json:"total"`
	StatusCounts map[string]int64 `json:"status_counts"`
	AuthorCounts []AuthorCount    `json:"author_counts"`
	TagCounts    []TagCount       `json:"tag_counts"`
	// CategoryCounts is TagCounts for categories; it ignores the category filter.
	CategoryCounts []TagCount `json:"category_counts"`
	// NextCursor and Remaining are the ListFilter.After of the next page and how
	// many entries follow this one. Both are set only in the order that lists by
	// cursor, and only when entries follow.
	NextCursor *db.Cursor `json:"next_cursor,omitempty"`
	Remaining  int64      `json:"remaining,omitempty"`
	// Links holds the entries that reference fields of Data link to, the first
	// few of each field, and Files the files in its media fields. An id that is
	// missing here no longer exists.
	Links map[uuid.UUID]LinkedEntry `json:"links,omitempty"`
	Files map[uuid.UUID]LinkedFile  `json:"files,omitempty"`
}

// ListPage is ListAll with the total, the status, author and tag counts, the
// titles behind links, and each entry's tags, revision note and last editor.
func (s *Store) ListPage(ctx context.Context, f ListFilter) (EntryPage, error) {
	// The page and the counts see different moments, so only a row past the page
	// says that more are left.
	if f.Sort == newestCreated {
		f.extra = 1
	}
	list, err := s.ListAll(ctx, f)
	if err != nil {
		return EntryPage{}, err
	}
	more := f.extra > 0 && len(list) > listLimit(f.Limit)
	if more {
		list = list[:listLimit(f.Limit)]
	}
	page := EntryPage{Data: list, StatusCounts: make(map[string]int64, len(statuses)), AuthorCounts: []AuthorCount{}, TagCounts: []TagCount{}, CategoryCounts: []TagCount{}}
	for status := range statuses {
		page.StatusCounts[status] = 0
	}
	rows, err := s.pool.Query(ctx, `WITH base AS MATERIALIZED (
			SELECT id, status, author_id, ($4 = '' OR status = $4) AS status_ok, ($9::uuid IS NULL OR author_id = $9) AS author_ok,
				`+listTagged+` AS tag_ok, `+listCategorized+` AS cat_ok
			FROM entries WHERE `+listWhere+`)
		SELECT 'stage' AS kind, status AS stage, NULL::uuid AS id, ''::text AS name, count(*) AS n
		FROM base WHERE author_ok AND tag_ok AND cat_ok GROUP BY status
		UNION ALL
		SELECT 'author', NULL, b.author_id, coalesce(nullif(u.display_name, ''), u.name, ''), count(*)
		FROM base b LEFT JOIN users u ON u.id = b.author_id
		WHERE b.status_ok AND b.tag_ok AND b.cat_ok GROUP BY b.author_id, u.display_name, u.name
		UNION ALL
		SELECT 'tag', NULL, t.id, t.name, count(*)
		FROM base b JOIN entry_terms et ON et.entry_id = b.id JOIN terms t ON t.id = et.term_id AND t.taxonomy = 'tag'
		WHERE b.status_ok AND b.author_ok AND b.cat_ok GROUP BY t.id, t.name
		UNION ALL
		SELECT 'category', NULL, t.id, t.name, count(*)
		FROM base b JOIN entry_terms et ON et.entry_id = b.id JOIN terms t ON t.id = et.term_id AND t.taxonomy = 'category'
		WHERE b.status_ok AND b.author_ok AND b.tag_ok GROUP BY t.id, t.name
		ORDER BY n DESC, name`, f.args()...)
	if err != nil {
		return EntryPage{}, err
	}
	for rows.Next() {
		var kind string
		var stage *string
		var a AuthorCount
		if err := rows.Scan(&kind, &stage, &a.ID, &a.Name, &a.Count); err != nil {
			rows.Close()
			return EntryPage{}, err
		}
		switch {
		case kind == "stage" && stage != nil:
			page.StatusCounts[*stage] = a.Count
			if f.Status == "" || f.Status == *stage {
				page.Total += a.Count
			}
		case kind == "author":
			page.AuthorCounts = append(page.AuthorCounts, a)
		case kind == "category" && a.ID != nil && len(page.CategoryCounts) < maxTagCounts:
			page.CategoryCounts = append(page.CategoryCounts, TagCount{ID: *a.ID, Name: a.Name, Count: a.Count})
		case kind == "tag" && a.ID != nil && len(page.TagCounts) < maxTagCounts:
			page.TagCounts = append(page.TagCounts, TagCount{ID: *a.ID, Name: a.Name, Count: a.Count})
		}
	}
	if err := rows.Err(); err != nil {
		return EntryPage{}, err
	}
	if err := s.entryTags(ctx, page.Data); err != nil {
		return EntryPage{}, err
	}
	if err := s.addLinks(ctx, f, &page); err != nil {
		return EntryPage{}, err
	}
	if err := s.addNext(ctx, f, more, &page); err != nil {
		return EntryPage{}, err
	}
	if err := s.scheduleFailures(ctx, page.Data); err != nil {
		return EntryPage{}, err
	}
	return page, s.lastChanges(ctx, page.Data)
}

// addNext sets page's NextCursor and Remaining.
func (s *Store) addNext(ctx context.Context, f ListFilter, more bool, page *EntryPage) error {
	if !more {
		return nil
	}
	last := page.Data[len(page.Data)-1]
	next := &db.Cursor{At: last.CreatedAt, ID: last.ID}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM entries WHERE `+listMatches+` AND `+listAfter,
		append(f.args(), next.Args()...)...).Scan(&page.Remaining); err != nil {
		return err
	}
	if page.Remaining > 0 {
		page.NextCursor = next
	}
	return nil
}

// scheduleFailures sets ScheduleFailureReason in list. The scheduler only makes
// such an entry a draft, which keeps its publish time, and stores no reason: the
// address gives it, and stops giving it once the entry could go live.
func (s *Store) scheduleFailures(ctx context.Context, list []Entry) error {
	var langs []redirects.Language
	for i, e := range list {
		if e.Status != "draft" || e.PublishAt == nil || e.PublishAt.After(time.Now()) ||
			e.PublishedAt != nil && !e.PublishedAt.Before(*e.PublishAt) {
			continue
		}
		if langs == nil {
			var err error
			if langs, err = redirects.AllLanguages(ctx, s.pool); err != nil {
				return err
			}
		}
		if redirects.EntryPathReservedForModel(redirects.EntryRef{Type: e.Type, Slug: e.Slug, Lang: e.Lang}, langs, s.model) {
			list[i].ScheduleFailureReason = ReservedPathReason
		}
	}
	return nil
}

// lastChanges copies each entry's revision note and last editor into list.
func (s *Store) lastChanges(ctx context.Context, list []Entry) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(list))
	at := make(map[uuid.UUID]int, len(list))
	for i, e := range list {
		ids[i] = e.ID
		at[e.ID] = i
	}
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.revision_note, e.updated_by, e.updated_by_agent,
			coalesce(nullif(u.display_name, ''), u.name, ''), m.storage_key
		FROM entries e LEFT JOIN users u ON u.id = e.updated_by LEFT JOIN media m ON m.id = u.avatar_media_id
		WHERE e.id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	var entryID uuid.UUID
	var note, agent, name string
	var userID *uuid.UUID
	var avatar *string
	_, err = pgx.ForEachRow(rows, []any{&entryID, &note, &userID, &agent, &name, &avatar}, func() error {
		i := at[entryID]
		list[i].RevisionNote = note
		if userID == nil && agent == "" {
			return nil
		}
		by := &UpdatedBy{ID: userID, Name: name, Agent: agent}
		if avatar != nil {
			url := "/media/" + *avatar
			by.AvatarURL = &url
		}
		list[i].UpdatedBy = by
		return nil
	})
	return err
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
		WHERE et.entry_id = ANY($1) AND t.taxonomy IN ('tag', 'category') ORDER BY t.name, t.id`, ids)
	if err != nil {
		return err
	}
	var entryID uuid.UUID
	var t TermSummary
	_, err = pgx.ForEachRow(rows, []any{&entryID, &t.ID, &t.Taxonomy, &t.Slug, &t.Name}, func() error {
		i := at[entryID]
		if t.Taxonomy == "category" {
			list[i].Categories = append(list[i].Categories, t)
		} else {
			list[i].Tags = append(list[i].Tags, t)
		}
		return nil
	})
	return err
}

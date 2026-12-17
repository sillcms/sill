package content

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// siteWeekStart is the start of the current week, Monday 00:00 in the site's
// time zone.
const siteWeekStart = `(date_trunc('week', now() AT TIME ZONE tz.name) AT TIME ZONE tz.name)`

// siteZone binds tz.name to the site's time zone, UTC when none is stored.
const siteZone = `(SELECT coalesce((SELECT timezone FROM site_settings LIMIT 1), 'UTC') AS name) tz`

// PipelineCounts counts one language's entries at each stage of the editorial
// pipeline, trash left out. Scheduled counts scheduled entries and live entries
// whose working draft is scheduled; Overdue counts unpublished entries whose
// assignment is past due; PublishedThisWeek starts on Monday in the site's
// time zone. ByAgent counts drafts whose last change came through an API token
// or OAuth app, keyed by that token or client's recorded name.
type PipelineCounts struct {
	Lang              string           `json:"lang"`
	Drafts            int64            `json:"drafts"`
	Overdue           int64            `json:"overdue"`
	Scheduled         int64            `json:"scheduled"`
	PublishedThisWeek int64            `json:"published_this_week"`
	InReview          int64            `json:"in_review"`
	ChangesRequested  int64            `json:"changes_requested"`
	ByAgent           map[string]int64 `json:"by_agent"`
}

// CountPipeline counts the pipeline in lang, or in the default language when
// lang is empty. A non-nil authorID counts only that author's entries.
func (s *Store) CountPipeline(ctx context.Context, lang string, authorID *uuid.UUID) (PipelineCounts, error) {
	code, err := s.AdminLanguage(ctx, lang)
	if err != nil {
		return PipelineCounts{}, err
	}
	out := PipelineCounts{Lang: code, ByAgent: map[string]int64{}}
	err = s.pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE e.status = 'draft'),
			count(*) FILTER (WHERE e.status IN ('draft', 'scheduled') AND EXISTS (SELECT 1 FROM entry_assignments a
				WHERE a.entry_id = e.id AND a.due_at < now())),
			count(*) FILTER (WHERE e.status = 'scheduled' OR (e.status IN ('published', 'private')
				AND EXISTS (SELECT 1 FROM entry_drafts d WHERE d.entry_id = e.id AND d.publish_at IS NOT NULL))),
			count(*) FILTER (WHERE e.status = 'published' AND e.published_at >= `+siteWeekStart+`),
			count(*) FILTER (WHERE EXISTS (SELECT 1 FROM entry_reviews r WHERE r.entry_id = e.id AND r.state = 'in_review')),
			count(*) FILTER (WHERE EXISTS (SELECT 1 FROM entry_reviews r WHERE r.entry_id = e.id AND r.state = 'changes_requested'))
		FROM entries e, `+siteZone+`
		WHERE e.lang = $1 AND e.status <> 'trash' AND ($2::uuid IS NULL OR e.author_id = $2)`,
		code, authorID).Scan(&out.Drafts, &out.Overdue, &out.Scheduled, &out.PublishedThisWeek, &out.InReview, &out.ChangesRequested)
	if err != nil {
		return PipelineCounts{}, err
	}
	rows, err := s.pool.Query(ctx, `SELECT updated_by_agent, count(*)
		FROM entries
		WHERE lang = $1 AND status = 'draft' AND updated_by_agent <> '' AND ($2::uuid IS NULL OR author_id = $2)
		GROUP BY updated_by_agent`, code, authorID)
	if err != nil {
		return PipelineCounts{}, err
	}
	var agent string
	var count int64
	_, err = pgx.ForEachRow(rows, []any{&agent, &count}, func() error {
		out.ByAgent[agent] = count
		return nil
	})
	return out, err
}

// AssignedEntry is an entry on a user's work list.
type AssignedEntry struct {
	ID     uuid.UUID `json:"id"`
	Type   string    `json:"type"`
	Lang   string    `json:"lang"`
	Title  string    `json:"title"`
	Status string    `json:"status"`
	DueAt  time.Time `json:"due_at"`
}

// MissingAltItem is an image without alt text in the default language and an
// entry that uses it.
type MissingAltItem struct {
	MediaID    uuid.UUID `json:"media_id"`
	Filename   string    `json:"filename"`
	URL        string    `json:"url"`
	EntryID    uuid.UUID `json:"entry_id"`
	EntryTitle string    `json:"entry_title"`
	EntryLang  string    `json:"entry_lang"`
}

// MissingAlt counts every image and entry pair and lists the first of them.
type MissingAlt struct {
	Count int64            `json:"count"`
	Items []MissingAltItem `json:"items"`
}

// ReviewWaitingEntry is an entry in review with the user as its reviewer.
type ReviewWaitingEntry struct {
	ID          uuid.UUID `json:"id"`
	Type        string    `json:"type"`
	Lang        string    `json:"lang"`
	Title       string    `json:"title"`
	Status      string    `json:"status"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// MyAssignments is the work waiting on one user.
type MyAssignments struct {
	OverdueDrafts  []AssignedEntry      `json:"overdue_drafts"`
	DueThisWeek    []AssignedEntry      `json:"due_this_week"`
	ReviewsWaiting []ReviewWaitingEntry `json:"reviews_waiting"`
	MissingAlt     MissingAlt           `json:"missing_alt"`
}

// Caps on MyAssignments: each entry list holds the oldest first.
const (
	maxAssignedEntries = 20
	maxMissingAltItems = 10
)

// missingAltPairs is each image without default-language alt text paired with
// an entry of $1's that uses it, live or in its working draft. An entry of
// the user's is one they wrote or are the editor of; a non-null $2 also
// limits it to entries $2 wrote.
const missingAltPairs = `SELECT DISTINCT m.id, m.filename, m.storage_key, e.id AS entry_id, e.title, e.lang, m.created_at
	FROM media_references r
	JOIN media m ON m.id = r.media_id
	JOIN entries e ON e.id = r.entry_id
	WHERE m.status = 'live' AND m.mime LIKE 'image/%' AND m.alt = '' AND e.status <> 'trash'
		AND (e.author_id = $1 OR EXISTS (SELECT 1 FROM entry_assignments a WHERE a.entry_id = e.id AND a.editor_id = $1))
		AND ($2::uuid IS NULL OR e.author_id = $2)`

// Assignments returns userID's overdue drafts, the entries due by the end of
// this week (Sunday in the site's time zone), the reviews waiting on them and
// the images missing alt text in their entries. Due lists hold unpublished
// entries userID is the editor of, and ReviewsWaiting holds entries userID is
// reviewing. Both span every language because they are one person's work, not
// one language's. A non-nil authorID keeps only entries that author wrote, the
// rule the entry list applies to callers who may not edit other people's
// entries. Missing alt text is left empty unless withMedia, since it names
// media files.
func (s *Store) Assignments(ctx context.Context, userID uuid.UUID, authorID *uuid.UUID, withMedia bool) (MyAssignments, error) {
	out := MyAssignments{OverdueDrafts: []AssignedEntry{}, DueThisWeek: []AssignedEntry{}, ReviewsWaiting: []ReviewWaitingEntry{}, MissingAlt: MissingAlt{Items: []MissingAltItem{}}}
	rows, err := s.pool.Query(ctx, `SELECT id, type, lang, title, status, due_at, overdue FROM (
			SELECT e.id, e.type, e.lang, e.title, e.status, a.due_at, a.due_at < now() AS overdue,
				row_number() OVER (PARTITION BY a.due_at < now() ORDER BY a.due_at, e.id) AS n
			FROM entry_assignments a JOIN entries e ON e.id = a.entry_id, `+siteZone+`
			WHERE a.editor_id = $1 AND e.status IN ('draft', 'scheduled') AND ($3::uuid IS NULL OR e.author_id = $3)
				AND a.due_at < `+siteWeekStart+` + interval '7 days') due
		WHERE n <= $2 ORDER BY due_at, id`, userID, maxAssignedEntries, authorID)
	if err != nil {
		return MyAssignments{}, err
	}
	var e AssignedEntry
	var overdue bool
	_, err = pgx.ForEachRow(rows, []any{&e.ID, &e.Type, &e.Lang, &e.Title, &e.Status, &e.DueAt, &overdue}, func() error {
		if overdue {
			out.OverdueDrafts = append(out.OverdueDrafts, e)
		} else {
			out.DueThisWeek = append(out.DueThisWeek, e)
		}
		return nil
	})
	if err != nil {
		return MyAssignments{}, err
	}
	rows, err = s.pool.Query(ctx, `SELECT e.id, e.type, e.lang, e.title, e.status, r.submitted_at
		FROM entry_reviews r
		JOIN entries e ON e.id = r.entry_id
		JOIN entry_assignments a ON a.entry_id = e.id
		WHERE a.reviewer_id = $1 AND r.state = 'in_review' AND e.status <> 'trash'
			AND ($3::uuid IS NULL OR e.author_id = $3)
		ORDER BY r.submitted_at, e.id LIMIT $2`, userID, maxAssignedEntries, authorID)
	if err != nil {
		return MyAssignments{}, err
	}
	var waiting ReviewWaitingEntry
	_, err = pgx.ForEachRow(rows, []any{&waiting.ID, &waiting.Type, &waiting.Lang, &waiting.Title, &waiting.Status, &waiting.SubmittedAt}, func() error {
		out.ReviewsWaiting = append(out.ReviewsWaiting, waiting)
		return nil
	})
	if err != nil {
		return MyAssignments{}, err
	}
	if !withMedia {
		return out, nil
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (`+missingAltPairs+`) p`, userID, authorID).Scan(&out.MissingAlt.Count); err != nil {
		return MyAssignments{}, err
	}
	if out.MissingAlt.Count == 0 {
		return out, nil
	}
	rows, err = s.pool.Query(ctx, `SELECT id, filename, storage_key, entry_id, title, lang FROM (`+missingAltPairs+`) p
		ORDER BY created_at DESC, id, entry_id LIMIT $3`, userID, authorID, maxMissingAltItems)
	if err != nil {
		return MyAssignments{}, err
	}
	var item MissingAltItem
	var key string
	_, err = pgx.ForEachRow(rows, []any{&item.MediaID, &item.Filename, &key, &item.EntryID, &item.EntryTitle, &item.EntryLang}, func() error {
		item.URL = "/media/" + key
		out.MissingAlt.Items = append(out.MissingAlt.Items, item)
		return nil
	})
	return out, err
}

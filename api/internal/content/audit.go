package content

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// WithAudit fills e's audit fields: who created, last changed, published and
// scheduled it, who last saved and scheduled its working draft, its revision
// note, why its schedule stopped and how many revisions it keeps. ScheduledBy is set only while e is
// scheduled, DraftScheduledBy only while its draft is.
func (s *Store) WithAudit(ctx context.Context, e Entry) (Entry, error) {
	var ids [7]*uuid.UUID
	var names [7]string
	var agent string
	var draftScheduled bool
	var count int
	err := s.pool.QueryRow(ctx, `SELECT
			e.created_by, coalesce(nullif(cu.display_name, ''), cu.name, ''),
			e.updated_by, coalesce(nullif(uu.display_name, ''), uu.name, ''), e.updated_by_agent,
			e.published_by, coalesce(nullif(pu.display_name, ''), pu.name, ''),
			e.scheduled_by, coalesce(nullif(su.display_name, ''), su.name, ''),
			d.updated_by, coalesce(nullif(du.display_name, ''), du.name, ''),
			d.scheduled_by, coalesce(nullif(ds.display_name, ''), ds.name, ''), d.publish_at IS NOT NULL,
			e.revision_note, (SELECT count(*) FROM entry_revisions r WHERE r.entry_id = e.id),
			e.updated_by_impersonator, coalesce(nullif(iu.display_name, ''), iu.name, '')
		FROM entries e
		LEFT JOIN users iu ON iu.id = e.updated_by_impersonator
		LEFT JOIN users cu ON cu.id = e.created_by
		LEFT JOIN users uu ON uu.id = e.updated_by
		LEFT JOIN users pu ON pu.id = e.published_by
		LEFT JOIN users su ON su.id = e.scheduled_by
		LEFT JOIN entry_drafts d ON d.entry_id = e.id
		LEFT JOIN users du ON du.id = d.updated_by
		LEFT JOIN users ds ON ds.id = d.scheduled_by
		WHERE e.id = $1`, e.ID).Scan(&ids[0], &names[0], &ids[1], &names[1], &agent,
		&ids[2], &names[2], &ids[3], &names[3], &ids[4], &names[4], &ids[5], &names[5], &draftScheduled,
		&e.RevisionNote, &count, &ids[6], &names[6])
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	by := func(i int) *UpdatedBy {
		if ids[i] == nil {
			return nil
		}
		return &UpdatedBy{ID: ids[i], Name: names[i]}
	}
	e.CreatedBy = by(0)
	if e.UpdatedBy = by(1); e.UpdatedBy != nil {
		e.UpdatedBy.Agent = agent
		if ids[6] != nil {
			e.UpdatedBy.Impersonator = &Impersonator{ID: ids[6], Name: names[6]}
		}
	}
	e.PublishedBy = by(2)
	if e.Status == "scheduled" {
		e.ScheduledBy = by(3)
	}
	e.DraftUpdatedBy = by(4)
	if draftScheduled {
		e.DraftScheduledBy = by(5)
	}
	e.RevisionCount = &count
	one := []Entry{e}
	err = s.scheduleFailures(ctx, one)
	return one[0], err
}

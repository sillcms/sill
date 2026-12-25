package content

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
)

// AgentDraft is a draft whose last change came through an API token or a
// connected app. Agent is the recorded name of that token or app, and Type the
// type's word in a sentence, such as "post".
type AgentDraft struct {
	ID    uuid.UUID
	Title string
	Type  string
	Agent string
}

// AgentDrafts lists the drafts that agents left from since until before until
// and that still wait for a review, newest first and at most limit, and counts
// them all. They come from u's own entry list, so u gets none that it leaves
// out. A nil since has no lower bound. A draft that was approved, or sent back
// and not changed since, waits for no review.
func (s *Store) AgentDrafts(ctx context.Context, tx pgx.Tx, u *auth.User, since *time.Time, until time.Time, limit int) ([]AgentDraft, int, error) {
	if !u.Has(auth.CapEntriesRead) {
		return nil, 0, nil
	}
	f := ListFilter{AuthorID: auth.OwnEntriesOnly(u), Status: "draft", UpdatedFrom: since, UpdatedTo: &until}
	rows, err := tx.Query(ctx, `SELECT id, title, type, updated_by_agent, count(*) OVER ()
		FROM entries
		WHERE `+listMatches+` AND updated_by_agent <> '' AND `+reviewStateSQL+` <> 'approved'
			AND NOT EXISTS (SELECT 1 FROM entry_reviews r WHERE r.entry_id = entries.id
				AND r.state = 'changes_requested' AND r.decided_at >= entries.updated_at)
		ORDER BY updated_at DESC, id LIMIT $21`, append(f.args(), limit)...)
	if err != nil {
		return nil, 0, err
	}
	singular := map[string]string{}
	for _, t := range s.model.Manifest().Types {
		singular[t.Key] = t.Singular
	}
	var list []AgentDraft
	var d AgentDraft
	var total int
	_, err = pgx.ForEachRow(rows, []any{&d.ID, &d.Title, &d.Type, &d.Agent, &total}, func() error {
		if name := singular[d.Type]; name != "" {
			d.Type = name
		}
		list = append(list, d)
		return nil
	})
	return list, total, err
}

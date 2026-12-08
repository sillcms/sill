package content

import (
	"context"

	"github.com/google/uuid"

	"gocms/api/internal/auth"
)

// updateLive saves an edit and, when it went to a published entry's working
// draft, publishes the draft, so tests of live edits see them go live.
func (s *Store) updateLive(ctx context.Context, id uuid.UUID, in Input, editor *auth.User) (Entry, error) {
	e, err := s.Update(ctx, id, in, editor)
	if err != nil || !e.HasDraft {
		return e, err
	}
	return s.PublishDraft(ctx, id, e.Version, editor)
}

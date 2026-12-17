package releases

import (
	"context"

	"github.com/google/uuid"
)

// PublishScheduled runs the per-release step of PublishDue for one id.
func (s *Store) PublishScheduled(ctx context.Context, id uuid.UUID) error {
	return s.publishScheduled(ctx, id)
}

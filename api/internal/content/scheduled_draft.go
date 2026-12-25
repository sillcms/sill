package content

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
	"gocms/api/internal/redirects"
)

// ScheduleDraft makes a published entry's working draft go live at publishAt.
// Calling it again moves the scheduled time and accepts the entry's current
// version as the one the scheduler may apply. The scheduling user's
// capabilities, and the approval the site may require, are checked again when
// the schedule applies, so a nil user is refused. While the site requires
// approval, a draft without an approval of its current version fails with
// ErrApprovalRequired.
func (s *Store) ScheduleDraft(ctx context.Context, id uuid.UUID, publishAt time.Time, u *auth.User) (Entry, error) {
	if !publishAt.After(time.Now()) {
		return Entry{}, ValidationError{Msg: "publish_at must be in the future", Field: "publish_at"}
	}
	if u == nil {
		return Entry{}, ErrForbidden
	}
	return s.inScheduleTx(ctx, id, u, func(tx pgx.Tx, before Entry, d draft) (Entry, error) {
		if err := requireApprovalTx(ctx, tx, id); err != nil {
			return Entry{}, err
		}
		if err := s.checkReservedPathTx(ctx, tx, before, d.in); err != nil {
			return Entry{}, err
		}
		version := before.Version + 1
		userID := u.ID
		scheduledBy := &userID
		if _, err := tx.Exec(ctx, `UPDATE entry_drafts SET publish_at = $2, scheduled_version = $3,
			scheduled_by = $4, scheduled_by_agent = $5, needs_review = false, needs_review_reason = NULL
			WHERE entry_id = $1`, id, publishAt, version, scheduledBy, u.Agent); err != nil {
			return Entry{}, err
		}
		if err := ReserveAddressesTx(ctx, tx, id); err != nil {
			return Entry{}, err
		}
		e, err := bumpVersionTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		if err := keepApprovalTx(ctx, tx, id, before.Version, e.Version); err != nil {
			return Entry{}, err
		}
		d.publishAt = &publishAt
		d.scheduledVersion = &version
		d.scheduledBy = scheduledBy
		d.needsReview = false
		d.needsReviewReason = nil
		return overlay(e, d), nil
	})
}

// CancelScheduledDraft keeps the working draft but removes its scheduled
// publication. A nil user is an internal caller and skips the permission check.
func (s *Store) CancelScheduledDraft(ctx context.Context, id uuid.UUID, u *auth.User) (Entry, error) {
	return s.inScheduleTx(ctx, id, u, func(tx pgx.Tx, before Entry, d draft) (Entry, error) {
		if d.publishAt == nil {
			return Entry{}, ErrNoScheduledChange
		}
		if _, err := tx.Exec(ctx, `UPDATE entry_drafts SET publish_at = NULL, scheduled_version = NULL,
			scheduled_by = NULL, scheduled_by_agent = '', needs_review = false, needs_review_reason = NULL
			WHERE entry_id = $1`, id); err != nil {
			return Entry{}, err
		}
		e, err := bumpVersionTx(ctx, tx, id)
		if err != nil {
			return Entry{}, err
		}
		d.publishAt = nil
		d.scheduledVersion = nil
		d.scheduledBy = nil
		d.needsReview = false
		d.needsReviewReason = nil
		return overlay(e, d), nil
	})
}

func (s *Store) inScheduleTx(ctx context.Context, id uuid.UUID, u *auth.User,
	fn func(pgx.Tx, Entry, draft) (Entry, error)) (Entry, error) {
	e, err := db.InTx(ctx, s.pool, func(tx pgx.Tx) (Entry, error) {
		if err := auth.LockSchedulingTx(ctx, tx, u); err != nil {
			return Entry{}, err
		}
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return Entry{}, err
		}
		before, err := ScanEntry(tx.QueryRow(ctx, `SELECT `+EntryCols+` FROM entries WHERE id = $1 FOR UPDATE`, id))
		if err != nil {
			return Entry{}, err
		}
		if u != nil && !auth.CanPublishEntry(u, before.AuthorID) {
			return Entry{}, ErrForbidden
		}
		if before.Status != "published" {
			return Entry{}, ValidationError{Msg: "only a published entry's working draft can be scheduled"}
		}
		d, ok, err := draftTx(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return Entry{}, err
		}
		if !ok {
			return Entry{}, ErrNoDraft
		}
		e, err := fn(tx, before, d)
		if err != nil {
			return Entry{}, err
		}
		return e, publishEntryChangedTx(ctx, tx, e, u)
	})
	return s.show(e), err
}

// ApplyDueDraft applies one scheduled working draft whose time has passed. A
// missing, future or already applied draft is a no-op. When the
// entry version moved after the schedule was made, the draft is marked
// needs_review and the live entry is left unchanged, as it is when the site
// requires approval and the draft has none of its current version. A
// validation or conflict failure is permanent, so it is recorded on the draft
// instead of returned for a job retry.
func (s *Store) ApplyDueDraft(ctx context.Context, id uuid.UUID) error {
	var publishAt *time.Time
	var scheduledVersion *int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := redirects.LockAddressesTx(ctx, tx); err != nil {
			return err
		}
		before, err := lockWithTranslationsTx(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		d, ok, err := draftTx(ctx, tx, id, "FOR UPDATE")
		if err != nil {
			return err
		}
		if !ok || d.publishAt == nil || d.needsReview || d.publishAt.After(time.Now()) {
			return nil
		}
		publishAt = copyTime(d.publishAt)
		scheduledVersion = copyInt(d.scheduledVersion)
		markNeedsReview := func(reason string) error {
			if _, err := tx.Exec(ctx, `UPDATE entry_drafts SET needs_review = true, needs_review_reason = $2
				WHERE entry_id = $1`, id, reason); err != nil {
				return err
			}
			return publishEntryChangedTx(ctx, tx, before, nil)
		}
		approved, err := approvalCurrentTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if !approved {
			return markNeedsReview(ErrApprovalRequired.Error())
		}
		if d.scheduledVersion == nil || *d.scheduledVersion != before.Version {
			return markNeedsReview("the entry changed after the change was scheduled")
		}
		scheduler, err := scheduledUserTx(ctx, tx, id, d.scheduledBy)
		if err != nil {
			return err
		}
		if scheduler == nil {
			return markNeedsReview("the user who scheduled the change no longer exists or was deactivated")
		}
		if !auth.CanPublishEntry(scheduler, before.AuthorID) {
			return markNeedsReview("the user who scheduled the change can no longer publish this entry")
		}
		_, err = s.writeLockedTx(ctx, tx, before, scheduler, false, nil, scheduler.Has(auth.CapRedirectsManage), func(tx pgx.Tx) (Entry, error) {
			if err := s.checkReservedPathTx(ctx, tx, before, d.in); err != nil {
				return Entry{}, err
			}
			base := before.draftBase(d.in, scheduler)
			base.unattended = true
			if err := s.resolveFieldsTx(ctx, tx, &d.in, base); err != nil {
				return Entry{}, err
			}
			if err := s.saveRevisionTx(ctx, tx, before, d.in, scheduler); err != nil {
				return Entry{}, err
			}
			if err := applyDraftTermsTx(ctx, tx, id); err != nil {
				return Entry{}, err
			}
			if _, ok, err := takeDraftTx(ctx, tx, id); err != nil {
				return Entry{}, err
			} else if !ok {
				return Entry{}, ErrNoDraft
			}
			e, err := s.applyTx(ctx, tx, id, d.in)
			if err != nil {
				return Entry{}, err
			}
			if err := recordChangeTx(ctx, tx, id, scheduler, nil); err != nil {
				return Entry{}, err
			}
			return e, recordPublisherTx(ctx, tx, id, scheduler)
		})
		return err
	})
	if err == nil {
		return nil
	}
	reason, permanent := permanentApplyReason(err)
	if !permanent {
		return err
	}
	if markErr := s.markApplyFailed(ctx, id, publishAt, scheduledVersion, reason); markErr != nil {
		return markErr
	}
	return nil
}

func copyTime(v *time.Time) *time.Time {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}

func copyInt(v *int) *int {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}

// scheduledUserTx loads the user who scheduled entryID's draft, with the agent
// they scheduled it through, or nil when that user is gone or deactivated.
func scheduledUserTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, id *uuid.UUID) (*auth.User, error) {
	u, err := auth.ActiveUserTx(ctx, tx, id)
	if u == nil || err != nil {
		return nil, err
	}
	return u, tx.QueryRow(ctx, `SELECT scheduled_by_agent FROM entry_drafts WHERE entry_id = $1`, entryID).Scan(&u.Agent)
}

func permanentApplyReason(err error) (string, bool) {
	var validation interface {
		error
		ValidationField() string
	}
	switch {
	case errors.As(err, &validation):
		return validation.Error(), true
	case errors.Is(err, db.ErrConflict), errors.Is(err, ErrForbidden):
		return err.Error(), true
	case db.IsUniqueViolation(err):
		return "the scheduled change conflicts with existing content", true
	case db.IsForeignKeyViolation(err), db.IsCheckViolation(err):
		return "the scheduled change is no longer valid", true
	}
	return "", false
}

// markApplyFailed records why a permanent apply failure stopped a schedule,
// unless the schedule it ran against has since been cancelled or replaced.
func (s *Store) markApplyFailed(ctx context.Context, id uuid.UUID, publishAt *time.Time, scheduledVersion *int, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		e := Entry{ID: id}
		err := tx.QueryRow(ctx, `UPDATE entry_drafts d SET needs_review = true, needs_review_reason = $4
			FROM entries e
			WHERE d.entry_id = $1 AND e.id = d.entry_id AND d.publish_at IS NOT DISTINCT FROM $2 AND d.scheduled_version IS NOT DISTINCT FROM $3
			RETURNING e.author_id, e.version, e.terms_version`,
			id, publishAt, scheduledVersion, reason).Scan(&e.AuthorID, &e.Version, &e.TermsVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return publishEntryChangedTx(ctx, tx, e, nil)
	})
}

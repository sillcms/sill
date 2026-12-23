package content

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"gocms/api/internal/auth"
	"gocms/api/internal/db"
)

// Review states an admin read reports. ReviewApprovalOutdated is never
// stored: it is an approval whose entry or terms have been saved since.
const (
	ReviewDraft            = "draft"
	ReviewInReview         = "in_review"
	ReviewChangesRequested = "changes_requested"
	ReviewApproved         = "approved"
	ReviewApprovalOutdated = "approval_outdated"
)

// ReviewStates are the values an admin entry list's review_state filter
// accepts.
var ReviewStates = []string{ReviewDraft, ReviewInReview, ReviewChangesRequested, ReviewApproved, ReviewApprovalOutdated}

// MaxReviewNote is the longest review note accepted, in characters.
const MaxReviewNote = 2000

// ErrNotInReview is returned when a review action needs an open review round
// and the entry has none.
var ErrNotInReview = db.Conflict("the entry is not in review")

// ErrApprovalRequired refuses to make an entry's content live while the site
// requires approval and the entry has no approval of its current version.
// Its text is also the reason a refused scheduled change records.
var ErrApprovalRequired = db.Conflict("approval required")

// Review is an entry's editorial review round. Version is the entry's current
// version; State is approval_outdated when it has passed ApprovedVersion or the
// entry's terms changed after the approval; TermsVersion counts changes to the
// entry's terms, as approve expects them. OverriddenBy is the administrator
// who last published the entry without a current approval.
type Review struct {
	EntryID         uuid.UUID  `json:"entry_id"`
	State           string     `json:"review_state"`
	Note            string     `json:"review_note"`
	ReviewerID      *uuid.UUID `json:"reviewer_id"`
	ReviewerName    *string    `json:"reviewer_name"`
	SubmittedBy     *uuid.UUID `json:"submitted_by"`
	SubmittedAt     *time.Time `json:"submitted_at"`
	DecidedBy       *uuid.UUID `json:"decided_by"`
	DecidedAt       *time.Time `json:"decided_at"`
	ApprovedVersion *int       `json:"approved_version"`
	ResetBy         *uuid.UUID `json:"reset_by"`
	ResetAt         *time.Time `json:"reset_at"`
	OverriddenBy    *uuid.UUID `json:"overridden_by"`
	OverriddenAt    *time.Time `json:"overridden_at"`
	Version         int        `json:"version"`
	TermsVersion    int        `json:"terms_version"`
}

// ReviewInput sends an entry for review. A non-nil ReviewerID becomes the
// entry's assigned reviewer under the same rule as Assign.
type ReviewInput struct {
	ReviewerID *uuid.UUID `json:"reviewer_id"`
	Note       string     `json:"note"`
}

// reviewState is the state an admin read reports for a stored state.
// termsCurrent is whether the approval covered the entry's current terms.
func reviewState(stored string, approvedVersion *int, version int, termsCurrent bool) string {
	switch {
	case stored == "":
		return ReviewDraft
	case stored == ReviewApproved && (approvedVersion == nil || *approvedVersion != version || !termsCurrent):
		return ReviewApprovalOutdated
	}
	return stored
}

// reviewStateSQL is reviewState for the entries row in scope, for list filters.
const reviewStateSQL = `coalesce((SELECT CASE WHEN r.state = 'approved' AND (r.approved_version IS DISTINCT FROM entries.version
			OR r.approved_terms_version IS DISTINCT FROM entries.terms_version)
		THEN 'approval_outdated' ELSE r.state END FROM entry_reviews r WHERE r.entry_id = entries.id), 'draft')`

func reviewNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxReviewNote {
		return "", ValidationError{Msg: fmt.Sprintf("note must be at most %d characters", MaxReviewNote), Field: "note"}
	}
	if !validText(note) {
		return "", ValidationError{Msg: "note must be valid text", Field: "note"}
	}
	return note, nil
}

// reviewLock is an entry and its review round. lockReviewTx reads it with the
// entry row share locked and the review row, when there is one, locked for
// update; WithReview reads it unlocked.
type reviewLock struct {
	authorID     *uuid.UUID
	status       string
	scheduled    bool
	version      int
	termsVersion int
	state        string
	submittedBy  *uuid.UUID
	reviewerID   *uuid.UUID
}

func lockReviewTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (reviewLock, error) {
	var l reviewLock
	err := tx.QueryRow(ctx, `SELECT author_id, status, version, terms_version FROM entries WHERE id = $1 FOR SHARE`, entryID).
		Scan(&l.authorID, &l.status, &l.version, &l.termsVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	// Its own statement: one that waited for the lock above would still see the
	// drafts and releases from before the wait.
	if err := tx.QueryRow(ctx, `SELECT `+goesLiveLaterSQL+` FROM entries e WHERE e.id = $1`, entryID).Scan(&l.scheduled); err != nil {
		return l, err
	}
	err = tx.QueryRow(ctx, `SELECT state, submitted_by FROM entry_reviews WHERE entry_id = $1 FOR UPDATE`, entryID).
		Scan(&l.state, &l.submittedBy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return l, err
	}
	err = tx.QueryRow(ctx, `SELECT reviewer_id FROM entry_assignments WHERE entry_id = $1`, entryID).Scan(&l.reviewerID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return l, err
	}
	return l, nil
}

// open reports whether a review round is under way.
func (l reviewLock) open() bool {
	return l.state != "" && l.state != ReviewDraft
}

// mayDecide reports whether u may approve or request changes: the assigned
// reviewer, or with none assigned anyone who may edit any entry, but never the
// user who submitted the round (https://github.com/sillcms/sill/issues/53) nor
// one who edited the entry since it last went live, which edited says
// (https://github.com/sillcms/sill/issues/364).
func (l reviewLock) mayDecide(u *auth.User, edited bool) bool {
	if u == nil || edited || (l.submittedBy != nil && *l.submittedBy == u.ID) {
		return false
	}
	if l.reviewerID != nil {
		return *l.reviewerID == u.ID
	}
	return u.Has(auth.CapEntriesEditAny)
}

// canSave is the check content.CheckSaveTx makes. A review round needs it too:
// an approval lets a scheduled entry go out, and losing one stops it.
func (l reviewLock) canSave(u *auth.User) bool {
	return auth.CanSaveEntry(u, l.authorID, l.status, l.scheduled)
}

// canDecide is the permission check decideReview runs: u may save the entry
// and may decide its round, and edited, whether u edited the entry since it
// last went live, is false.
func (l reviewLock) canDecide(u *auth.User, edited bool) bool {
	return l.canSave(u) && l.mayDecide(u, edited)
}

// awaitingDecision reports whether the round can be approved or sent back
// now: it is open and changes have not already been requested.
func (l reviewLock) awaitingDecision() bool {
	return l.open() && l.state != ReviewChangesRequested
}

// canWithdraw is the permission check WithdrawReview runs: the user who
// submitted the round, while they can still reach the entry, or one who may
// edit any entry. A scheduled entry also needs the right to publish it.
func (l reviewLock) canWithdraw(u *auth.User) bool {
	submitter := u != nil && l.submittedBy != nil && *l.submittedBy == u.ID
	return auth.CanAccessEntry(u, l.authorID) && (submitter || u.Has(auth.CapEntriesEditAny)) &&
		(!l.scheduled || auth.CanPublishEntry(u, l.authorID))
}

func reviewTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (Review, error) {
	var r Review
	var stored *string
	var note *string
	var termsCurrent bool
	err := tx.QueryRow(ctx, `SELECT e.id, e.version, e.terms_version, r.state, r.note, a.reviewer_id, rv.name,
			r.submitted_by, r.submitted_at, r.decided_by, r.decided_at, r.approved_version, r.reset_by, r.reset_at,
			r.overridden_by, r.overridden_at, r.approved_terms_version IS NOT DISTINCT FROM e.terms_version
		FROM entries e
		LEFT JOIN entry_reviews r ON r.entry_id = e.id
		LEFT JOIN entry_assignments a ON a.entry_id = e.id
		LEFT JOIN users rv ON rv.id = a.reviewer_id
		WHERE e.id = $1`, entryID).Scan(&r.EntryID, &r.Version, &r.TermsVersion, &stored, &note, &r.ReviewerID, &r.ReviewerName,
		&r.SubmittedBy, &r.SubmittedAt, &r.DecidedBy, &r.DecidedAt, &r.ApprovedVersion, &r.ResetBy, &r.ResetAt,
		&r.OverriddenBy, &r.OverriddenAt, &termsCurrent)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.State = reviewState(deref(stored), r.ApprovedVersion, r.Version, termsCurrent)
	r.Note = deref(note)
	return r, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SubmitForReview opens a review round on the entry, replacing any earlier
// one. u must be able to edit the entry, and to publish it while it is
// scheduled. A reviewer who cannot edit it is a
// ValidationError on reviewer_id and changes nothing.
func (s *Store) SubmitForReview(ctx context.Context, entryID uuid.UUID, in ReviewInput, u *auth.User) (Review, error) {
	note, err := reviewNote(in.Note)
	if err != nil {
		return Review{}, err
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Review, error) {
		l, err := lockReviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		if !l.canSave(u) {
			return Review{}, ErrForbidden
		}
		if in.ReviewerID != nil {
			if err := checkAssigneeTx(ctx, tx, *in.ReviewerID, "reviewer_id", "reviewer", l.authorID, l.status); err != nil {
				return Review{}, err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO entry_assignments (entry_id, reviewer_id, assigned_by) VALUES ($1, $2, $3)
				ON CONFLICT (entry_id) DO UPDATE SET reviewer_id = EXCLUDED.reviewer_id,
					assigned_by = EXCLUDED.assigned_by, updated_at = now()`, entryID, *in.ReviewerID, u.ID); err != nil {
				return Review{}, err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO entry_reviews (entry_id, state, submitted_by, submitted_at, note)
			VALUES ($1, 'in_review', $2, now(), $3)
			ON CONFLICT (entry_id) DO UPDATE SET state = 'in_review', submitted_by = EXCLUDED.submitted_by,
				submitted_at = EXCLUDED.submitted_at, decided_by = NULL, decided_at = NULL, approved_version = NULL,
				approved_terms_version = NULL, note = EXCLUDED.note, reset_by = NULL, reset_at = NULL,
				overridden_by = NULL, overridden_at = NULL, updated_at = now()`, entryID, u.ID, note); err != nil {
			return Review{}, err
		}
		r, err := reviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		return r, publishReviewChangedTx(ctx, tx, entryID, l.authorID, u)
	})
}

// ApproveReview approves the entry at expectedVersion with its terms at
// expectedTermsVersion, the versions the reviewer read. It returns
// StaleVersionError when the entry or its terms have changed since,
// ErrForbidden when u may not decide the round and ErrNotInReview when no
// round is open or changes were requested.
func (s *Store) ApproveReview(ctx context.Context, entryID uuid.UUID, expectedVersion int, expectedTermsVersion *int, u *auth.User) (Review, error) {
	if expectedVersion <= 0 {
		return Review{}, ValidationError{Msg: "expected_version is required", Field: "expected_version"}
	}
	if expectedTermsVersion == nil || *expectedTermsVersion < 0 {
		return Review{}, ValidationError{Msg: "expected_terms_version is required", Field: "expected_terms_version"}
	}
	return s.decideReview(ctx, entryID, u, func(tx pgx.Tx, l reviewLock) error {
		if expectedVersion != l.version || *expectedTermsVersion != l.termsVersion {
			return StaleVersionError{Current: l.version}
		}
		_, err := tx.Exec(ctx, `UPDATE entry_reviews SET state = 'approved', approved_version = $2,
			approved_terms_version = $4, decided_by = $3,
			decided_at = now(), note = '', updated_at = now() WHERE entry_id = $1`, entryID, l.version, u.ID, l.termsVersion)
		return err
	})
}

// RequestChanges sends the entry back to its submitter with note, which is
// required. Errors are as for ApproveReview.
func (s *Store) RequestChanges(ctx context.Context, entryID uuid.UUID, note string, u *auth.User) (Review, error) {
	note, err := reviewNote(note)
	if err != nil {
		return Review{}, err
	}
	if note == "" {
		return Review{}, ValidationError{Msg: "note is required", Field: "note"}
	}
	return s.decideReview(ctx, entryID, u, func(tx pgx.Tx, l reviewLock) error {
		_, err := tx.Exec(ctx, `UPDATE entry_reviews SET state = 'changes_requested', approved_version = NULL,
			approved_terms_version = NULL, decided_by = $2, decided_at = now(), note = $3, updated_at = now() WHERE entry_id = $1`, entryID, u.ID, note)
		return err
	})
}

func (s *Store) decideReview(ctx context.Context, entryID uuid.UUID, u *auth.User, apply func(pgx.Tx, reviewLock) error) (Review, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Review, error) {
		l, err := lockReviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		var edited bool
		if u != nil {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entry_review_editors WHERE entry_id = $1 AND user_id = $2)`,
				entryID, u.ID).Scan(&edited); err != nil {
				return Review{}, err
			}
		}
		if !l.canDecide(u, edited) {
			return Review{}, ErrForbidden
		}
		if !l.awaitingDecision() {
			return Review{}, ErrNotInReview
		}
		if err := apply(tx, l); err != nil {
			return Review{}, err
		}
		r, err := reviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		return r, publishReviewChangedTx(ctx, tx, entryID, l.authorID, u)
	})
}

// WithdrawReview ends the entry's review round and returns it to draft. Only
// the user who submitted the round, while they can still reach the entry, or
// one who may edit any entry may, and for a scheduled entry only with the right
// to publish it; others get ErrForbidden.
func (s *Store) WithdrawReview(ctx context.Context, entryID uuid.UUID, u *auth.User) (Review, error) {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) (Review, error) {
		l, err := lockReviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		if !l.canWithdraw(u) {
			return Review{}, ErrForbidden
		}
		if !l.open() {
			return Review{}, ErrNotInReview
		}
		if err := endReviewTx(ctx, tx, entryID, &u.ID); err != nil {
			return Review{}, err
		}
		r, err := reviewTx(ctx, tx, entryID)
		if err != nil {
			return Review{}, err
		}
		return r, publishReviewChangedTx(ctx, tx, entryID, l.authorID, u)
	})
}

// WithReview adds the entry's review state, reviewer, who submitted its open
// review round, whether u may save it, and whether u may decide or withdraw
// that round now, for the admin entry detail. One statement reads them all, so they agree with each
// other. A flag is true only when the matching review route would accept u's
// credential and its store check would pass. session reports whether u signed
// in with a browser session, which approving needs.
func (s *Store) WithReview(ctx context.Context, e Entry, u *auth.User, session bool) (Entry, error) {
	var l reviewLock
	var state, note *string
	var approved *int
	var termsCurrent, edited bool
	var userID *uuid.UUID
	if u != nil {
		userID = &u.ID
	}
	err := s.pool.QueryRow(ctx, `SELECT e.author_id, e.status, `+goesLiveLaterSQL+`, e.version, r.state, r.approved_version,
			r.approved_terms_version IS NOT DISTINCT FROM e.terms_version, r.note, r.submitted_by, a.reviewer_id, rv.name,
			EXISTS (SELECT 1 FROM entry_review_editors ed WHERE ed.entry_id = e.id AND ed.user_id = $2)
		FROM entries e
		LEFT JOIN entry_reviews r ON r.entry_id = e.id
		LEFT JOIN entry_assignments a ON a.entry_id = e.id
		LEFT JOIN users rv ON rv.id = a.reviewer_id
		WHERE e.id = $1`, e.ID, userID).
		Scan(&l.authorID, &l.status, &l.scheduled, &l.version, &state, &approved, &termsCurrent, &note,
			&l.submittedBy, &l.reviewerID, &e.ReviewerName, &edited)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	if state != nil {
		l.state = *state
	}
	e.ReviewState, e.ReviewNote = reviewState(l.state, approved, e.Version, termsCurrent), ""
	if note != nil {
		e.ReviewNote = *note
	}
	e.ReviewerID = l.reviewerID
	e.ReviewSubmittedBy = nil
	if l.open() {
		e.ReviewSubmittedBy = l.submittedBy
	}
	routes := reviewRoutesAllow(u)
	save := routes && l.canSave(u)
	decide := routes && session && l.canDecide(u, edited) && l.awaitingDecision()
	withdraw := routes && l.canWithdraw(u) && l.open()
	e.CanSave, e.CanDecideReview, e.CanWithdrawReview = &save, &decide, &withdraw
	return e, nil
}

// reviewRoutesAllow reports whether u's credential passes the guards in front
// of the save, decide and withdraw routes: a token with write access and
// entries:edit_own within its scopes.
func reviewRoutesAllow(u *auth.User) bool {
	return u != nil && !u.ReadOnly && u.Has(auth.CapEntriesEditOwn)
}

// endReviewTx returns an open review round to draft, recording by as who
// ended it. It does nothing when no round is open.
func endReviewTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, by *uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE entry_reviews SET state = 'draft', note = '', reset_by = $2, reset_at = now(), updated_at = now()
		WHERE entry_id = $1 AND state <> 'draft'`, entryID, by)
	return err
}

// EndReviewsTx ends the open review round of each entry in ids, recording the
// entry's published_by as who ended it, and forgets who edited them. The
// scheduler calls it for the entries it publishes.
func EndReviewsTx(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE entry_reviews r SET state = 'draft', note = '', reset_by = e.published_by,
			reset_at = now(), updated_at = now()
		FROM entries e WHERE e.id = r.entry_id AND r.entry_id = ANY($1) AND r.state <> 'draft'`, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM entry_review_editors WHERE entry_id = ANY($1)`, ids)
	return err
}

// wentLiveTx ends the entry's review round, recording by as who ended it, and
// forgets who edited it: the content it approved is now live.
func wentLiveTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, by *uuid.UUID) error {
	if err := endReviewTx(ctx, tx, entryID, by); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM entry_review_editors WHERE entry_id = $1`, entryID)
	return err
}

// recordReviewEditorTx records userID as having edited the entry since it last
// went live, so they may not decide its review.
func recordReviewEditorTx(ctx context.Context, tx pgx.Tx, entryID, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO entry_review_editors (entry_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		entryID, userID)
	return err
}

// approvalCurrentTx reports whether the entry's review is approved at its
// current version and terms, or the site does not require approval. Callers
// hold the entry row locked.
func approvalCurrentTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT NOT coalesce((SELECT require_approval FROM site_settings), false)
		OR EXISTS (SELECT 1 FROM entry_reviews r JOIN entries e ON e.id = r.entry_id
			WHERE r.entry_id = $1 AND r.state = 'approved' AND r.approved_version = e.version
				AND r.approved_terms_version IS NOT DISTINCT FROM e.terms_version)`, entryID).Scan(&ok)
	return ok, err
}

// requireApprovalTx returns ErrApprovalRequired unless approvalCurrentTx.
func requireApprovalTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID) error {
	ok, err := approvalCurrentTx(ctx, tx, entryID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrApprovalRequired
	}
	return nil
}

// keepApprovalTx moves a current approval from version from to version to,
// for a change that bumps the version without touching content, such as
// scheduling it.
func keepApprovalTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, from, to int) error {
	_, err := tx.Exec(ctx, `UPDATE entry_reviews SET approved_version = $3
		WHERE entry_id = $1 AND state = 'approved' AND approved_version = $2`, entryID, from, to)
	return err
}

// recordOverrideTx records u as the administrator who published the entry
// without a current approval.
func recordOverrideTx(ctx context.Context, tx pgx.Tx, entryID uuid.UUID, u *auth.User) error {
	_, err := tx.Exec(ctx, `INSERT INTO entry_reviews (entry_id, state, overridden_by, overridden_at)
		VALUES ($1, 'draft', $2, now())
		ON CONFLICT (entry_id) DO UPDATE SET overridden_by = EXCLUDED.overridden_by,
			overridden_at = EXCLUDED.overridden_at, updated_at = now()`, entryID, u.ID)
	return err
}

// IsReviewInProgress reports whether the entry has a review round in review.
func (s *Store) IsReviewInProgress(ctx context.Context, entryID uuid.UUID) (bool, error) {
	var open bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entry_reviews WHERE entry_id = $1 AND state = 'in_review')`,
		entryID).Scan(&open)
	return open, err
}

// reviewFields copies each entry's review state and note into list. Entries
// with no review round are in draft.
func (s *Store) reviewFields(ctx context.Context, list []Entry) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(list))
	at := make(map[uuid.UUID]int, len(list))
	for i, e := range list {
		ids[i] = e.ID
		at[e.ID] = i
		list[i].ReviewState = ReviewDraft
	}
	rows, err := s.pool.Query(ctx, `SELECT r.entry_id, r.state, r.approved_version, r.note,
			r.approved_terms_version IS NOT DISTINCT FROM e.terms_version
		FROM entry_reviews r JOIN entries e ON e.id = r.entry_id WHERE r.entry_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	var entryID uuid.UUID
	var state, note string
	var approved *int
	var termsCurrent bool
	_, err = pgx.ForEachRow(rows, []any{&entryID, &state, &approved, &note, &termsCurrent}, func() error {
		i := at[entryID]
		list[i].ReviewState = reviewState(state, approved, list[i].Version, termsCurrent)
		list[i].ReviewNote = note
		return nil
	})
	return err
}

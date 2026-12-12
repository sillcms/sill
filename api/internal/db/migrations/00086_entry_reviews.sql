-- +goose Up
-- One row per entry that has been sent for review. An entry without a row is
-- in draft. A row goes back to state 'draft' when the round ends (withdrawn,
-- reviewer removed or entry published) so reset_by and reset_at say who ended
-- it. An approval is out of date when approved_version is below the entry's
-- version; that state is derived, not stored.
CREATE TABLE IF NOT EXISTS entry_reviews (
    entry_id         uuid PRIMARY KEY REFERENCES entries (id) ON DELETE CASCADE,
    state            text NOT NULL CHECK (state IN ('draft', 'in_review', 'changes_requested', 'approved')),
    submitted_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    submitted_at     timestamptz,
    decided_by       uuid REFERENCES users (id) ON DELETE SET NULL,
    decided_at       timestamptz,
    approved_version integer,
    note             text NOT NULL DEFAULT '',
    reset_by         uuid REFERENCES users (id) ON DELETE SET NULL,
    reset_at         timestamptz,
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS entry_reviews_submitted_by ON entry_reviews (submitted_by);
CREATE INDEX IF NOT EXISTS entry_reviews_decided_by ON entry_reviews (decided_by);
CREATE INDEX IF NOT EXISTS entry_reviews_reset_by ON entry_reviews (reset_by);

-- +goose Down
DROP TABLE IF EXISTS entry_reviews;

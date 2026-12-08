-- +goose Up
-- A published entry's working draft can go live at publish_at. scheduled_version
-- is the entry version the schedule was made against; needs_review keeps a due
-- draft from applying after the entry moved on. scheduled_by decides what the
-- scheduler may do when the change comes due.
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS publish_at timestamptz;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS scheduled_version integer;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS needs_review boolean NOT NULL DEFAULT false;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS needs_review_reason text;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS scheduled_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS entry_drafts_scheduled_by ON entry_drafts (scheduled_by);
CREATE INDEX IF NOT EXISTS entry_drafts_due_publish_at ON entry_drafts (publish_at)
    WHERE publish_at IS NOT NULL AND NOT needs_review;

-- +goose Down
DROP INDEX IF EXISTS entry_drafts_due_publish_at;
DROP INDEX IF EXISTS entry_drafts_scheduled_by;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS scheduled_by;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS needs_review_reason;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS needs_review;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS scheduled_version;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS publish_at;

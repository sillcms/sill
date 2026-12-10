-- +goose Up
-- The latest source change that flagged a translation: when and by whom.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_changed_at timestamptz;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_changed_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS entries_source_changed_by ON entries (source_changed_by);

-- +goose Down
DROP INDEX IF EXISTS entries_source_changed_by;
ALTER TABLE entries DROP COLUMN IF EXISTS source_changed_by;
ALTER TABLE entries DROP COLUMN IF EXISTS source_changed_at;

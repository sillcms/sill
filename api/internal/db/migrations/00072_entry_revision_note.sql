-- +goose Up
-- Who last changed an entry, the API token or OAuth app they used if any, and
-- the note they left on the latest revision, for the admin entry list.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS updated_by uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS updated_by_agent text NOT NULL DEFAULT '';
ALTER TABLE entries ADD COLUMN IF NOT EXISTS revision_note text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS entries_updated_by ON entries (updated_by);

-- +goose Down
DROP INDEX IF EXISTS entries_updated_by;
ALTER TABLE entries DROP COLUMN IF EXISTS revision_note;
ALTER TABLE entries DROP COLUMN IF EXISTS updated_by_agent;
ALTER TABLE entries DROP COLUMN IF EXISTS updated_by;

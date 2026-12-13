-- +goose Up
ALTER TABLE entries ADD COLUMN IF NOT EXISTS cover_media_id uuid REFERENCES media (id) ON DELETE SET NULL;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS excerpt text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS entries_cover_media_id ON entries (cover_media_id);

ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS cover_media_id uuid REFERENCES media (id) ON DELETE SET NULL;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS excerpt text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS entry_drafts_cover_media_id ON entry_drafts (cover_media_id);

-- +goose Down
DROP INDEX IF EXISTS entry_drafts_cover_media_id;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS excerpt;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS cover_media_id;
DROP INDEX IF EXISTS entries_cover_media_id;
ALTER TABLE entries DROP COLUMN IF EXISTS excerpt;
ALTER TABLE entries DROP COLUMN IF EXISTS cover_media_id;

-- +goose Up
-- A share link opens either one entry or one release. A release link shows
-- each entry in the release with its pinned content, and follows the release's
-- membership until the link expires or is turned off.
ALTER TABLE preview_links ALTER COLUMN entry_id DROP NOT NULL;
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS release_id uuid REFERENCES releases (id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS preview_links_release_id ON preview_links (release_id, created_at DESC);
ALTER TABLE preview_links DROP CONSTRAINT IF EXISTS preview_links_one_target;
ALTER TABLE preview_links ADD CONSTRAINT preview_links_one_target CHECK ((entry_id IS NULL) <> (release_id IS NULL));


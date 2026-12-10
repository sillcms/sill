-- +goose Up
-- Folders organize the admin media library only; storage keys and public
-- addresses do not depend on them. RESTRICT keeps a folder from being deleted
-- while it still holds files or subfolders.
CREATE TABLE IF NOT EXISTS media_folders (
    id         uuid PRIMARY KEY,
    name       text NOT NULL,
    parent_id  uuid REFERENCES media_folders (id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS media_folders_parent_id ON media_folders (parent_id);
CREATE UNIQUE INDEX IF NOT EXISTS media_folders_sibling_name
    ON media_folders (COALESCE(parent_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name));

ALTER TABLE media ADD COLUMN IF NOT EXISTS folder_id uuid REFERENCES media_folders (id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS media_folder_id ON media (folder_id);

-- +goose Down
DROP INDEX IF EXISTS media_folder_id;
ALTER TABLE media DROP COLUMN IF EXISTS folder_id;
DROP TABLE IF EXISTS media_folders;

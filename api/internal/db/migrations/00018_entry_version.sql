-- +goose Up
-- Editors send the version they loaded; a save against an older one is refused
-- so two tabs cannot overwrite each other.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS version integer NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE entries DROP COLUMN IF EXISTS version;

-- +goose Up
ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS error text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS error;

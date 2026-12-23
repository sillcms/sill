-- +goose Up
ALTER TABLE wordpress_import_runs ADD COLUMN IF NOT EXISTS create_accounts boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE wordpress_import_runs DROP COLUMN IF EXISTS create_accounts;

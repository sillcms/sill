-- +goose Up
-- Runs without a recorded decision, such as an unfinished import that can still
-- be retried, must not create accounts: who started them is not known.
ALTER TABLE wordpress_import_runs ADD COLUMN IF NOT EXISTS create_accounts boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE wordpress_import_runs DROP COLUMN IF EXISTS create_accounts;

-- +goose Up
ALTER TABLE login_history ADD COLUMN IF NOT EXISTS provider_key text NOT NULL DEFAULT '';
ALTER TABLE login_history ADD COLUMN IF NOT EXISTS provider_name text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE login_history DROP COLUMN IF EXISTS provider_key;
ALTER TABLE login_history DROP COLUMN IF EXISTS provider_name;

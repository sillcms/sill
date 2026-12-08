-- +goose Up
ALTER TABLE idempotency_keys ADD COLUMN IF NOT EXISTS location text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE idempotency_keys DROP COLUMN IF EXISTS location;

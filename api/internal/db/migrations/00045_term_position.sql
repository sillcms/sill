-- +goose Up
ALTER TABLE terms ADD COLUMN IF NOT EXISTS position integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE terms DROP COLUMN IF EXISTS position;

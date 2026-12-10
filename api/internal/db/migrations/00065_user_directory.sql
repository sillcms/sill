-- +goose Up
-- can_publish narrows a role that can publish; it never adds publishing to a contributor.
ALTER TABLE users ADD COLUMN IF NOT EXISTS can_publish boolean NOT NULL DEFAULT true;
ALTER TABLE users ADD COLUMN IF NOT EXISTS deactivated_at timestamptz;

-- +goose Down
ALTER TABLE users DROP COLUMN IF EXISTS deactivated_at;
ALTER TABLE users DROP COLUMN IF EXISTS can_publish;

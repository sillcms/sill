-- +goose Up
ALTER TABLE pending_publish_changes ADD COLUMN IF NOT EXISTS entry_id uuid;

-- +goose Down
ALTER TABLE pending_publish_changes DROP COLUMN IF EXISTS entry_id;

-- +goose Up
CREATE INDEX IF NOT EXISTS login_history_created_idx ON login_history (created_at DESC, id);

-- +goose Down
DROP INDEX IF EXISTS login_history_created_idx;

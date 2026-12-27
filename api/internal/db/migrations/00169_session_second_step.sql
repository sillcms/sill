-- +goose Up
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS second_step_at timestamptz;

-- +goose Down
ALTER TABLE admin_sessions DROP COLUMN IF EXISTS second_step_at;

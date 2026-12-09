-- +goose Up
CREATE TABLE IF NOT EXISTS user_preferences (
    user_id       uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    admin_locale  text NOT NULL DEFAULT '',
    home_sections jsonb NOT NULL DEFAULT '[]',
    updated_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS user_preferences;

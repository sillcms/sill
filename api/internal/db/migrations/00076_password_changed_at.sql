-- +goose Up
-- When the current password was set, for the change_every_days reminder. NULL
-- means no password (passkey or single sign-on only). Existing passwords start
-- their clock at this migration because their real age is unknown.
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_changed_at timestamptz;
UPDATE users SET password_changed_at = now()
    WHERE password_hash IS NOT NULL AND password_changed_at IS NULL;

-- +goose Down
ALTER TABLE users DROP COLUMN IF EXISTS password_changed_at;

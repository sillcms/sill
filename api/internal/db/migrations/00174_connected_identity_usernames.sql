-- +goose Up
-- A provider account without an email, such as GitHub, is shown by the
-- username it had at its last sign-in or connect.
ALTER TABLE user_identities ADD COLUMN IF NOT EXISTS username text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE user_identities DROP COLUMN IF EXISTS username;

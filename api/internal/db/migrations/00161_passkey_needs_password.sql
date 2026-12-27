-- +goose Up
-- needs_password is true for a passkey that a password change or reset kept, until
-- its owner uses it after the new password. Until then it opens nothing alone.
ALTER TABLE passkey_credentials ADD COLUMN IF NOT EXISTS needs_password boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE passkey_credentials DROP COLUMN IF EXISTS needs_password;

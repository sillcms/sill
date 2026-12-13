-- +goose Up
-- A used code stays until it expires, so a replay can find and revoke the tokens issued from it.
ALTER TABLE oauth_authorization_codes ADD COLUMN IF NOT EXISTS used_at timestamptz;
ALTER TABLE oauth_authorization_codes ADD COLUMN IF NOT EXISTS family_id uuid;
ALTER TABLE oauth_access_tokens ADD COLUMN IF NOT EXISTS family_id uuid;
CREATE INDEX IF NOT EXISTS oauth_access_tokens_family_id ON oauth_access_tokens (family_id);

-- +goose Down
DROP INDEX IF EXISTS oauth_access_tokens_family_id;
ALTER TABLE oauth_access_tokens DROP COLUMN IF EXISTS family_id;
ALTER TABLE oauth_authorization_codes DROP COLUMN IF EXISTS family_id;
ALTER TABLE oauth_authorization_codes DROP COLUMN IF EXISTS used_at;

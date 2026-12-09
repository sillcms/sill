-- +goose Up
ALTER TABLE users ADD COLUMN IF NOT EXISTS display_name text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS admin_language text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS time_zone text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS theme text NOT NULL DEFAULT 'system'
    CHECK (theme IN ('system', 'light', 'dark'));
ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_media_id uuid REFERENCES media (id) ON DELETE SET NULL;
-- Set by an external identity provider that owns the address; NULL means the CMS manages it.
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_managed_by text;
CREATE INDEX IF NOT EXISTS users_avatar_media_id ON users (avatar_media_id);

-- token_hash stays NULL until the mail job issues the link, so the plaintext
-- token never sits in a queued job's arguments.
CREATE TABLE IF NOT EXISTS email_changes (
    user_id    uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    new_email  text NOT NULL,
    token_hash bytea UNIQUE,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS email_changes;
DROP INDEX IF EXISTS users_avatar_media_id;
ALTER TABLE users DROP COLUMN IF EXISTS email_managed_by;
ALTER TABLE users DROP COLUMN IF EXISTS avatar_media_id;
ALTER TABLE users DROP COLUMN IF EXISTS theme;
ALTER TABLE users DROP COLUMN IF EXISTS time_zone;
ALTER TABLE users DROP COLUMN IF EXISTS admin_language;
ALTER TABLE users DROP COLUMN IF EXISTS display_name;

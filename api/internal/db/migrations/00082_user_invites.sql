-- +goose Up
-- An invitation to join the admin. token_hash is NULL while the mail job has
-- yet to issue the link; only the SHA-256 of a link's token is stored.
CREATE TABLE IF NOT EXISTS user_invites (
    id           uuid PRIMARY KEY,
    email        text NOT NULL,
    role         text NOT NULL CHECK (role IN ('administrator', 'editor', 'author', 'contributor')),
    can_publish  boolean NOT NULL DEFAULT true,
    note         text NOT NULL DEFAULT '',
    invited_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    token_hash   bytea UNIQUE,
    expires_at   timestamptz NOT NULL,
    email_status text NOT NULL CHECK (email_status IN ('queued', 'sent', 'failed', 'not_sent')),
    -- Raised by every resend or copied link; a mail job acts only on the
    -- generation it was queued for.
    email_generation bigint NOT NULL DEFAULT 1,
    last_sent_at timestamptz,
    used_at      timestamptz,
    used_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    revoked_at   timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS user_invites_invited_by ON user_invites (invited_by);
CREATE INDEX IF NOT EXISTS user_invites_used_by ON user_invites (used_by);
-- Expiry is left out because an index predicate cannot call now(); creating
-- an invite clears an expired one for the same email first.
CREATE UNIQUE INDEX IF NOT EXISTS user_invites_open_email ON user_invites (email)
    WHERE used_at IS NULL AND revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS user_invites_created_at ON user_invites (created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS user_invites;

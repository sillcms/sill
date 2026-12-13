-- +goose Up
-- A share link opens an entry's working copy, draft included, for anyone holding the token.
-- Only the token's SHA-256 hash is stored; the plaintext is shown once, when the link is made.
CREATE TABLE IF NOT EXISTS preview_links (
    id             uuid PRIMARY KEY,
    entry_id       uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    token_hash     bytea NOT NULL UNIQUE,
    created_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL,
    open_count     integer NOT NULL DEFAULT 0,
    last_opened_at timestamptz,
    revoked_at     timestamptz
);
CREATE INDEX IF NOT EXISTS preview_links_entry_id ON preview_links (entry_id, created_at DESC);
CREATE INDEX IF NOT EXISTS preview_links_created_by ON preview_links (created_by);

-- +goose Down
DROP TABLE IF EXISTS preview_links;

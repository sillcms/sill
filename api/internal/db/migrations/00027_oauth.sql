-- +goose Up
CREATE TABLE IF NOT EXISTS oauth_clients (
    client_id     text PRIMARY KEY,
    name          text NOT NULL,
    redirect_uris text[] NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS oauth_authorization_codes (
    code_hash       bytea PRIMARY KEY,
    client_id       text NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    redirect_uri    text NOT NULL,
    scopes          text[] NOT NULL,
    code_challenge  text NOT NULL,
    expires_at      timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS oauth_authorization_codes_client_id ON oauth_authorization_codes (client_id);
CREATE INDEX IF NOT EXISTS oauth_authorization_codes_user_id ON oauth_authorization_codes (user_id);

CREATE TABLE IF NOT EXISTS oauth_authorization_states (
    state_hash      bytea PRIMARY KEY,
    client_id       text NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id      uuid NOT NULL REFERENCES admin_sessions (id) ON DELETE CASCADE,
    redirect_uri    text NOT NULL,
    scopes          text[] NOT NULL,
    code_challenge  text NOT NULL,
    expires_at      timestamptz NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE oauth_authorization_states ADD COLUMN IF NOT EXISTS session_id uuid REFERENCES admin_sessions (id) ON DELETE CASCADE;
DELETE FROM oauth_authorization_states WHERE session_id IS NULL;
ALTER TABLE oauth_authorization_states ALTER COLUMN session_id SET NOT NULL;
CREATE INDEX IF NOT EXISTS oauth_authorization_states_client_id ON oauth_authorization_states (client_id);
CREATE INDEX IF NOT EXISTS oauth_authorization_states_user_id ON oauth_authorization_states (user_id);
CREATE INDEX IF NOT EXISTS oauth_authorization_states_session_id ON oauth_authorization_states (session_id);

CREATE TABLE IF NOT EXISTS oauth_access_tokens (
    token_hash  bytea PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    client_id   text NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    scopes      text[] NOT NULL,
    expires_at  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS oauth_access_tokens_user_id ON oauth_access_tokens (user_id);
CREATE INDEX IF NOT EXISTS oauth_access_tokens_client_id ON oauth_access_tokens (client_id);

CREATE TABLE IF NOT EXISTS oauth_refresh_tokens (
    token_hash  bytea PRIMARY KEY,
    family_id   uuid NOT NULL,
    user_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    client_id   text NOT NULL REFERENCES oauth_clients (client_id) ON DELETE CASCADE,
    scopes      text[] NOT NULL,
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS oauth_refresh_tokens_user_id ON oauth_refresh_tokens (user_id);
CREATE INDEX IF NOT EXISTS oauth_refresh_tokens_client_id ON oauth_refresh_tokens (client_id);
CREATE INDEX IF NOT EXISTS oauth_refresh_tokens_family_id ON oauth_refresh_tokens (family_id);

-- +goose Down
DROP TABLE IF EXISTS oauth_refresh_tokens;
DROP TABLE IF EXISTS oauth_access_tokens;
DROP TABLE IF EXISTS oauth_authorization_states;
DROP TABLE IF EXISTS oauth_authorization_codes;
DROP TABLE IF EXISTS oauth_clients;

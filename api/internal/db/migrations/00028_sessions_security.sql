-- +goose Up
CREATE TABLE IF NOT EXISTS session_policy (
    id                    boolean PRIMARY KEY DEFAULT true CHECK (id),
    idle_seconds          integer NOT NULL DEFAULT 7200 CHECK (idle_seconds BETWEEN 60 AND 31536000),
    absolute_seconds      integer NOT NULL DEFAULT 86400 CHECK (absolute_seconds BETWEEN 300 AND 31536000),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CHECK (idle_seconds <= absolute_seconds)
);
INSERT INTO session_policy (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS ip_address text NOT NULL DEFAULT '';
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS user_agent text NOT NULL DEFAULT '';
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS token_created_at timestamptz NOT NULL DEFAULT now();

CREATE TABLE IF NOT EXISTS session_token_grace (
    token_hash bytea PRIMARY KEY,
    session_id uuid NOT NULL REFERENCES admin_sessions (id) ON DELETE CASCADE,
    successor  text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS session_token_grace_session_id ON session_token_grace (session_id);
CREATE INDEX IF NOT EXISTS session_token_grace_expires_at ON session_token_grace (expires_at);

CREATE TABLE IF NOT EXISTS login_history (
    id         uuid PRIMARY KEY,
    user_id    uuid REFERENCES users (id) ON DELETE SET NULL,
    email      text NOT NULL,
    success    boolean NOT NULL,
    ip_address text NOT NULL DEFAULT '',
    user_agent text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS login_history_user_created ON login_history (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS login_history_email_created ON login_history (email, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS login_history;
DROP TABLE IF EXISTS session_token_grace;
ALTER TABLE admin_sessions DROP COLUMN IF EXISTS token_created_at;
ALTER TABLE admin_sessions DROP COLUMN IF EXISTS user_agent;
ALTER TABLE admin_sessions DROP COLUMN IF EXISTS ip_address;
DROP TABLE IF EXISTS session_policy;

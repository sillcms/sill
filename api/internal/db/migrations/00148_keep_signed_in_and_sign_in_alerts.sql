-- +goose Up
-- method is how the session was signed in, with login_history's names; it is
-- empty for a session that began before this column.
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS keep_signed_in boolean NOT NULL DEFAULT false;
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS method text NOT NULL DEFAULT ''
    CHECK (method IN ('', 'password', 'totp', 'recovery_code', 'passkey', 'oidc'));
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS keep_signed_in boolean NOT NULL DEFAULT false;

-- One row per run of failed sign-ins on an account. succeeded_at is set when a
-- sign-in worked right after the run.
CREATE TABLE IF NOT EXISTS sign_in_alerts (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    first_failed_at timestamptz NOT NULL,
    last_failed_at  timestamptz NOT NULL,
    succeeded_at    timestamptz,
    dismissed_at    timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sign_in_alerts_user_idx ON sign_in_alerts (user_id, last_failed_at DESC);

-- +goose Down
DROP TABLE IF EXISTS sign_in_alerts;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS keep_signed_in;
ALTER TABLE admin_sessions
    DROP COLUMN IF EXISTS method,
    DROP COLUMN IF EXISTS keep_signed_in;

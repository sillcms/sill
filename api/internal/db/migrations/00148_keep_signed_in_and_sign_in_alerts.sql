-- +goose Up
-- method is how the session was signed in, with login_history's names; it is
-- empty for a session that began before this column.
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS keep_signed_in boolean NOT NULL DEFAULT false;
ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS method text NOT NULL DEFAULT ''
    CHECK (method IN ('', 'password', 'totp', 'recovery_code', 'passkey', 'oidc'));
-- keep_signed_in_offs counts saves that leave the switch off. A single sign-on
-- state that asks to be kept stores the count it saw; it is null otherwise.
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS keep_signed_in_offs bigint;
ALTER TABLE session_policy ADD COLUMN IF NOT EXISTS keep_signed_in_offs bigint NOT NULL DEFAULT 0;

-- The switch starts on only where the session times are still the defaults. An
-- administrator who chose other times, shorter or longer, turns it on themselves.
ALTER TABLE session_policy ADD COLUMN IF NOT EXISTS allow_keep_signed_in boolean;
UPDATE session_policy SET allow_keep_signed_in = (idle_seconds = 7200 AND absolute_seconds = 86400)
    WHERE allow_keep_signed_in IS NULL;
ALTER TABLE session_policy
    ALTER COLUMN allow_keep_signed_in SET DEFAULT true,
    ALTER COLUMN allow_keep_signed_in SET NOT NULL;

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
ALTER TABLE session_policy
    DROP COLUMN IF EXISTS keep_signed_in_offs,
    DROP COLUMN IF EXISTS allow_keep_signed_in;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS keep_signed_in_offs;
ALTER TABLE admin_sessions
    DROP COLUMN IF EXISTS method,
    DROP COLUMN IF EXISTS keep_signed_in;

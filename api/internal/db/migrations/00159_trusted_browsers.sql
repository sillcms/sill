-- +goose Up
-- app_off_since and passkey_off_since are null while an authenticator app and a
-- passkey count as a second step. Otherwise they hold when an administrator took
-- the method away, and people who only had that one count their days from it.
ALTER TABLE two_factor_policy
    ADD COLUMN IF NOT EXISTS app_off_since timestamptz,
    ADD COLUMN IF NOT EXISTS passkey_off_since timestamptz,
    ADD COLUMN IF NOT EXISTS allow_trusted_browsers boolean NOT NULL DEFAULT false;
ALTER TABLE two_factor_policy DROP CONSTRAINT IF EXISTS two_factor_policy_one_method_check;
ALTER TABLE two_factor_policy ADD CONSTRAINT two_factor_policy_one_method_check
    CHECK (app_off_since IS NULL OR passkey_off_since IS NULL);

-- method_off_since is when a method that the user had stopped counting. It is set
-- when that method is deleted, so that the days to set up another one stay.
ALTER TABLE users ADD COLUMN IF NOT EXISTS method_off_since timestamptz;

-- One row per browser that skips the second step of one user. Whatever ends the
-- trust deletes the row, except that a row past expires_at waits for the cleanup.
CREATE TABLE IF NOT EXISTS trusted_browsers (
    id           uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash   bytea NOT NULL UNIQUE,
    user_agent   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    expires_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS trusted_browsers_user_idx ON trusted_browsers (user_id);

-- trusted_browser is a password sign-in that skipped its second step.
ALTER TABLE admin_sessions DROP CONSTRAINT IF EXISTS admin_sessions_method_check;
ALTER TABLE admin_sessions ADD CONSTRAINT admin_sessions_method_check
    CHECK (method IN ('', 'password', 'totp', 'recovery_code', 'passkey', 'oidc', 'trusted_browser'));
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey', 'oidc', 'trusted_browser'));

-- +goose Down
DELETE FROM login_history WHERE method = 'trusted_browser';
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey', 'oidc'));
DELETE FROM admin_sessions WHERE method = 'trusted_browser';
ALTER TABLE admin_sessions DROP CONSTRAINT IF EXISTS admin_sessions_method_check;
ALTER TABLE admin_sessions ADD CONSTRAINT admin_sessions_method_check
    CHECK (method IN ('', 'password', 'totp', 'recovery_code', 'passkey', 'oidc'));
DROP TABLE IF EXISTS trusted_browsers;
ALTER TABLE users DROP COLUMN IF EXISTS method_off_since;
ALTER TABLE two_factor_policy DROP CONSTRAINT IF EXISTS two_factor_policy_one_method_check;
ALTER TABLE two_factor_policy
    DROP COLUMN IF EXISTS allow_trusted_browsers,
    DROP COLUMN IF EXISTS passkey_off_since,
    DROP COLUMN IF EXISTS app_off_since;

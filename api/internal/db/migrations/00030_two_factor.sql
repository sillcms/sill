-- +goose Up
CREATE TABLE IF NOT EXISTS user_totp (
    user_id              uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret_ciphertext    text NOT NULL,
    recovery_code_hashes jsonb NOT NULL,
    enabled              boolean NOT NULL DEFAULT false,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS two_factor_policy (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    required_roles text[] NOT NULL DEFAULT '{}',
    updated_at     timestamptz NOT NULL DEFAULT now()
);
INSERT INTO two_factor_policy (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

ALTER TABLE user_totp ADD COLUMN IF NOT EXISTS last_used_step bigint;

ALTER TABLE admin_sessions ADD COLUMN IF NOT EXISTS second_factor_state text NOT NULL DEFAULT 'verified';
ALTER TABLE admin_sessions DROP CONSTRAINT IF EXISTS admin_sessions_second_factor_state_check;
ALTER TABLE admin_sessions ADD CONSTRAINT admin_sessions_second_factor_state_check
    CHECK (second_factor_state IN ('verified', 'pending_verification', 'pending_enrollment'));

ALTER TABLE login_history ADD COLUMN IF NOT EXISTS method text NOT NULL DEFAULT 'password';
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp'));

-- +goose Down
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history DROP COLUMN IF EXISTS method;
ALTER TABLE admin_sessions DROP CONSTRAINT IF EXISTS admin_sessions_second_factor_state_check;
ALTER TABLE admin_sessions DROP COLUMN IF EXISTS second_factor_state;
DROP TABLE IF EXISTS two_factor_policy;
DROP TABLE IF EXISTS user_totp;

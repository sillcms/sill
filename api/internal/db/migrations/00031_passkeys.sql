-- +goose Up
CREATE TABLE IF NOT EXISTS passkey_handles (
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    rp_id      text NOT NULL,
    handle     bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, rp_id),
    UNIQUE (rp_id, handle)
);

CREATE TABLE IF NOT EXISTS passkey_credentials (
    id                 uuid PRIMARY KEY,
    user_id            uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    rp_id              text NOT NULL,
    credential_id      bytea NOT NULL,
    public_key         bytea NOT NULL,
    attestation_type   text NOT NULL DEFAULT '',
    attestation_format text NOT NULL DEFAULT '',
    transports         text[] NOT NULL DEFAULT '{}',
    aaguid             bytea NOT NULL DEFAULT '',
    attachment         text NOT NULL DEFAULT '',
    sign_count         bigint NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    clone_warning      boolean NOT NULL DEFAULT false,
    flags              integer NOT NULL DEFAULT 0,
    backup_eligible    boolean NOT NULL DEFAULT false,
    backup_state       boolean NOT NULL DEFAULT false,
    name               text NOT NULL DEFAULT 'Passkey',
    created_at         timestamptz NOT NULL DEFAULT now(),
    last_used_at       timestamptz,
    UNIQUE (rp_id, credential_id)
);
CREATE INDEX IF NOT EXISTS passkey_credentials_user_id ON passkey_credentials (user_id);

CREATE TABLE IF NOT EXISTS passkey_challenges (
    challenge  text PRIMARY KEY,
    ceremony   text NOT NULL CHECK (ceremony IN ('register', 'login')),
    user_id    uuid REFERENCES users (id) ON DELETE CASCADE,
    session_id uuid REFERENCES admin_sessions (id) ON DELETE CASCADE,
    data       jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS passkey_challenges_user_id ON passkey_challenges (user_id);
CREATE INDEX IF NOT EXISTS passkey_challenges_session_id ON passkey_challenges (session_id);
CREATE INDEX IF NOT EXISTS passkey_challenges_expires_at ON passkey_challenges (expires_at);

ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey'));

-- +goose Down
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp'));
DROP TABLE IF EXISTS passkey_challenges;
DROP TABLE IF EXISTS passkey_credentials;
DROP TABLE IF EXISTS passkey_handles;

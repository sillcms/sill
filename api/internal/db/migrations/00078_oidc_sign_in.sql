-- +goose Up
-- One row per sign-in started with the OpenID Connect provider. Both the state
-- and the browser-binding cookie are stored as SHA-256 hashes, and the PKCE
-- verifier and nonce only sealed, so a database read cannot finish a sign-in.
-- The callback deletes the row it uses, which makes each state single-use.
CREATE TABLE IF NOT EXISTS oidc_sign_in_states (
    state_hash   bytea PRIMARY KEY,
    binding_hash bytea NOT NULL,
    sealed       text NOT NULL,
    redirect_to  text NOT NULL,
    expires_at   timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS oidc_sign_in_states_expires_at_idx ON oidc_sign_in_states (expires_at);

-- The provider account a user signs in with. Provider tokens are never kept;
-- issuer and subject are what the ID token identifies the account by.
CREATE TABLE IF NOT EXISTS user_identities (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    issuer          text NOT NULL,
    subject         text NOT NULL CHECK (subject <> ''),
    email           text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_sign_in_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (issuer, subject)
);
CREATE INDEX IF NOT EXISTS user_identities_user_id_idx ON user_identities (user_id);

-- Who may sign in with the provider. An empty allowed_domains list allows any
-- domain. link_verified_email lets a verified provider email sign in to an
-- existing account with that email; it suits a provider that owns the
-- domain's mailboxes, such as Google for a Google Workspace domain.
CREATE TABLE IF NOT EXISTS oidc_policy (
    id                  boolean PRIMARY KEY DEFAULT true CHECK (id),
    allowed_domains     text[] NOT NULL DEFAULT '{}',
    default_role        text NOT NULL DEFAULT 'contributor'
        CHECK (default_role IN ('editor', 'author', 'contributor')),
    invite_only         boolean NOT NULL DEFAULT true,
    link_verified_email boolean NOT NULL DEFAULT false,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
INSERT INTO oidc_policy (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey', 'oidc'));

-- +goose Down
DELETE FROM login_history WHERE method = 'oidc';
ALTER TABLE login_history DROP CONSTRAINT IF EXISTS login_history_method_check;
ALTER TABLE login_history ADD CONSTRAINT login_history_method_check
    CHECK (method IN ('password', 'totp', 'recovery_code', 'reauth_password', 'reauth_totp', 'passkey'));
DROP TABLE IF EXISTS oidc_policy;
DROP TABLE IF EXISTS user_identities;
DROP TABLE IF EXISTS oidc_sign_in_states;

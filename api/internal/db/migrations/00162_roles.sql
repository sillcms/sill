-- +goose Up
-- key is made from the first name of a role and never changes. The capabilities
-- of the four built-in roles are in the code (auth.RoleCapabilities): their rows
-- hold names, and the capabilities column counts for the other roles only.
CREATE TABLE IF NOT EXISTS roles (
    key          text PRIMARY KEY CHECK (key ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(key) <= 60),
    label        text NOT NULL CHECK (label <> ''),
    description  text NOT NULL DEFAULT '',
    capabilities text[] NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS roles_label_key ON roles (lower(label));
INSERT INTO roles (key, label, description) VALUES
    ('administrator', 'Administrator', 'Everything, including users, settings and webhooks.'),
    ('editor', 'Editor', 'Publishes and edits anyone''s entries; manages media, menus, terms and redirects.'),
    ('author', 'Author', 'Writes, publishes and uploads media for their own entries.'),
    ('contributor', 'Contributor', 'Writes drafts of their own entries; cannot publish.')
ON CONFLICT DO NOTHING;

CREATE INDEX IF NOT EXISTS users_role_idx ON users (role);
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_fkey;
ALTER TABLE users ADD CONSTRAINT users_role_fkey FOREIGN KEY (role) REFERENCES roles (key);

-- A used or revoked invitation outlives its role and then names none.
CREATE INDEX IF NOT EXISTS user_invites_role_idx ON user_invites (role);
ALTER TABLE user_invites ALTER COLUMN role DROP NOT NULL;
ALTER TABLE user_invites DROP CONSTRAINT IF EXISTS user_invites_role_check;
ALTER TABLE user_invites ADD CONSTRAINT user_invites_role_check
    CHECK (role IS NOT NULL OR used_at IS NOT NULL OR revoked_at IS NOT NULL);
ALTER TABLE user_invites DROP CONSTRAINT IF EXISTS user_invites_role_fkey;
ALTER TABLE user_invites ADD CONSTRAINT user_invites_role_fkey
    FOREIGN KEY (role) REFERENCES roles (key) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS oidc_policy_default_role_idx ON oidc_policy (default_role);
ALTER TABLE oidc_policy DROP CONSTRAINT IF EXISTS oidc_policy_default_role_check;
ALTER TABLE oidc_policy ADD CONSTRAINT oidc_policy_default_role_check CHECK (default_role <> 'administrator');
ALTER TABLE oidc_policy DROP CONSTRAINT IF EXISTS oidc_policy_default_role_fkey;
ALTER TABLE oidc_policy ADD CONSTRAINT oidc_policy_default_role_fkey
    FOREIGN KEY (default_role) REFERENCES roles (key);

-- +goose Down
ALTER TABLE oidc_policy DROP CONSTRAINT IF EXISTS oidc_policy_default_role_fkey;
ALTER TABLE user_invites DROP CONSTRAINT IF EXISTS user_invites_role_fkey;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_fkey;
DROP INDEX IF EXISTS oidc_policy_default_role_idx;
DROP INDEX IF EXISTS user_invites_role_idx;
DROP INDEX IF EXISTS users_role_idx;
UPDATE users SET role = 'contributor' WHERE role NOT IN ('administrator', 'editor', 'author', 'contributor');
UPDATE user_invites SET role = 'contributor'
    WHERE role IS NULL OR role NOT IN ('administrator', 'editor', 'author', 'contributor');
UPDATE oidc_policy SET default_role = 'contributor' WHERE default_role NOT IN ('editor', 'author', 'contributor');
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check
    CHECK (role IN ('administrator', 'editor', 'author', 'contributor'));
ALTER TABLE user_invites DROP CONSTRAINT IF EXISTS user_invites_role_check;
ALTER TABLE user_invites ADD CONSTRAINT user_invites_role_check
    CHECK (role IN ('administrator', 'editor', 'author', 'contributor'));
ALTER TABLE user_invites ALTER COLUMN role SET NOT NULL;
ALTER TABLE oidc_policy DROP CONSTRAINT IF EXISTS oidc_policy_default_role_check;
ALTER TABLE oidc_policy ADD CONSTRAINT oidc_policy_default_role_check
    CHECK (default_role IN ('editor', 'author', 'contributor'));
DROP TABLE IF EXISTS roles;

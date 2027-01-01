-- +goose Up
CREATE TABLE IF NOT EXISTS network_access (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    mode text NOT NULL CHECK (mode IN ('off', 'watch', 'on')),
    networks jsonb NOT NULL DEFAULT '[]',
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    confirm_by timestamptz,
    former jsonb,
    CHECK ((confirm_by IS NULL) = (former IS NULL))
);
CREATE INDEX IF NOT EXISTS network_access_updated_by ON network_access (updated_by);

CREATE TABLE IF NOT EXISTS network_access_attempts (
    settings_id boolean NOT NULL DEFAULT true REFERENCES network_access(id) ON DELETE CASCADE,
    address text NOT NULL,
    kind text NOT NULL,
    subject text NOT NULL DEFAULT '',
    day date NOT NULL,
    count bigint NOT NULL,
    blocked_count bigint NOT NULL,
    last_at timestamptz NOT NULL,
    PRIMARY KEY (address, kind, subject, day)
);
CREATE INDEX IF NOT EXISTS network_access_attempts_settings ON network_access_attempts (settings_id);
CREATE INDEX IF NOT EXISTS network_access_attempts_last_at ON network_access_attempts (last_at);

ALTER TABLE audit_log DROP CONSTRAINT IF EXISTS audit_log_via_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_via_check CHECK (via IN ('admin', 'api_token', 'connected_app', 'mcp', 'system'));

-- +goose Down
DROP TABLE IF EXISTS network_access_attempts;
DROP TABLE IF EXISTS network_access;

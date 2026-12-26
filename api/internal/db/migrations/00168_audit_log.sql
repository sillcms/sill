-- +goose Up
-- One row for one successful admin, API-token, connected-app or MCP write.
-- user_id and impersonator_id become null when either person is deleted; the
-- row and the item's copied name stay.
CREATE TABLE IF NOT EXISTS audit_log (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         uuid REFERENCES users (id) ON DELETE SET NULL,
    impersonator_id uuid REFERENCES users (id) ON DELETE SET NULL,
    -- Stays true when the administrator is gone.
    impersonated    boolean NOT NULL DEFAULT false,
    -- The API token or the connected app's grant. No foreign key: the row outlives it.
    token_id        uuid,
    token_name      text NOT NULL DEFAULT '',
    via             text NOT NULL CHECK (via IN ('admin', 'api_token', 'connected_app', 'mcp')),
    action          text NOT NULL,
    object_kind     text NOT NULL,
    object_id       text NOT NULL DEFAULT '',
    object_name     text NOT NULL DEFAULT '' CHECK (char_length(object_name) <= 200),
    -- The entry draft the merged saves belong to; not shown.
    draft_id        uuid,
    changes         integer NOT NULL DEFAULT 1 CHECK (changes >= 1),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
-- The audit log merges the saves of one draft and keeps those of the entry's next
-- draft apart. An entry gets a new draft_id each time it is published.
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS draft_id uuid NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE entries ADD COLUMN IF NOT EXISTS draft_id uuid;
CREATE INDEX IF NOT EXISTS audit_log_user_id_idx ON audit_log (user_id, created_at DESC, id);
CREATE INDEX IF NOT EXISTS audit_log_impersonator_id_idx ON audit_log (impersonator_id);
CREATE INDEX IF NOT EXISTS audit_log_created_idx ON audit_log (created_at DESC, id);
CREATE INDEX IF NOT EXISTS audit_log_action_idx ON audit_log (action, created_at DESC, id);
CREATE INDEX IF NOT EXISTS audit_log_object_kind_idx ON audit_log (object_kind, created_at DESC, id);

-- +goose Down
DROP TABLE IF EXISTS audit_log;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS draft_id;
ALTER TABLE entries DROP COLUMN IF EXISTS draft_id;

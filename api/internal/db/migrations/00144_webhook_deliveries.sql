-- +goose Up
-- secret holds a plain secret only until the server has moved it to
-- secret_sealed at its next start.
ALTER TABLE webhook_endpoints
    ADD COLUMN IF NOT EXISTS name                       text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS languages                  text[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS disabled_at                timestamptz,
    ADD COLUMN IF NOT EXISTS disabled_reason            text NOT NULL DEFAULT '' CHECK (disabled_reason IN ('', 'manual', 'failures')),
    ADD COLUMN IF NOT EXISTS failures                   integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS failing_since              timestamptz,
    ADD COLUMN IF NOT EXISTS last_duration_ms           integer,
    ADD COLUMN IF NOT EXISTS secret_sealed              text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS previous_secret_sealed     text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS previous_secret_expires_at timestamptz,
    ALTER COLUMN secret SET DEFAULT '';

-- id has no default: it comes from River's job sequence, because deliveries sent
-- before this table existed carried their job's id in X-CMS-Delivery and
-- receivers use it to skip repeats.
CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id              bigint PRIMARY KEY,
    endpoint_id     uuid NOT NULL REFERENCES webhook_endpoints (id) ON DELETE CASCADE,
    event           text NOT NULL,
    payload         jsonb NOT NULL,
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'waiting', 'delivered', 'failed', 'dropped')),
    attempts        integer NOT NULL DEFAULT 0,
    status_code     integer,
    error           text NOT NULL DEFAULT '',
    response_body   text NOT NULL DEFAULT '',
    duration_ms     integer,
    last_attempt_at timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS webhook_deliveries_endpoint_idx ON webhook_deliveries (endpoint_id, id DESC);

-- +goose Down
DROP TABLE IF EXISTS webhook_deliveries;
ALTER TABLE webhook_endpoints
    DROP COLUMN IF EXISTS name,
    DROP COLUMN IF EXISTS languages,
    DROP COLUMN IF EXISTS disabled_at,
    DROP COLUMN IF EXISTS disabled_reason,
    DROP COLUMN IF EXISTS failures,
    DROP COLUMN IF EXISTS failing_since,
    DROP COLUMN IF EXISTS last_duration_ms,
    DROP COLUMN IF EXISTS secret_sealed,
    DROP COLUMN IF EXISTS previous_secret_sealed,
    DROP COLUMN IF EXISTS previous_secret_expires_at;

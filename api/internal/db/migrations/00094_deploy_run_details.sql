-- +goose Up
-- kind says what started a run. Rows from before this migration keep the
-- 'unknown' default: nothing recorded whether they were publishes or
-- republishes. failure_reason is one of the fixed sentences in
-- deploy/failure.go; the error text stays in detail, which no route returns,
-- and build output goes only to the server log.
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'unknown';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS pages_total integer;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS pages_done integer;
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS failed_page text NOT NULL DEFAULT '';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS failure_reason text NOT NULL DEFAULT '';
ALTER TABLE deploys DROP CONSTRAINT IF EXISTS deploys_kind_check;
ALTER TABLE deploys ADD CONSTRAINT deploys_kind_check
    CHECK (kind IN ('unknown', 'publish', 'republish', 'hook', 'cache_clear', 'cache_purge'));

-- +goose Down
ALTER TABLE deploys DROP CONSTRAINT IF EXISTS deploys_kind_check;
ALTER TABLE deploys DROP COLUMN IF EXISTS failure_reason;
ALTER TABLE deploys DROP COLUMN IF EXISTS failed_page;
ALTER TABLE deploys DROP COLUMN IF EXISTS pages_done;
ALTER TABLE deploys DROP COLUMN IF EXISTS pages_total;
ALTER TABLE deploys DROP COLUMN IF EXISTS kind;

-- +goose Up
CREATE TABLE IF NOT EXISTS deploy_hook_settings (
    name    text PRIMARY KEY,
    enabled boolean NOT NULL DEFAULT true,
    runs    text NOT NULL DEFAULT 'publish' CHECK (runs IN ('publish', 'manual'))
);

ALTER TABLE deploys ADD COLUMN IF NOT EXISTS hook_name text NOT NULL DEFAULT '';
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS hook_http_status integer;
CREATE INDEX IF NOT EXISTS deploys_hook_name_id_idx
    ON deploys (hook_name, id DESC) WHERE hook_name <> '';

-- +goose Down
DROP INDEX IF EXISTS deploys_hook_name_id_idx;
ALTER TABLE deploys DROP COLUMN IF EXISTS hook_http_status;
ALTER TABLE deploys DROP COLUMN IF EXISTS hook_name;
DROP TABLE IF EXISTS deploy_hook_settings;

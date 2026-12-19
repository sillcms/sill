-- +goose Up
-- agent_settings: the AI usage policy, crawler rules, agent surfaces and JSON-LD
-- switches. A missing key means "use the default" (the SITE_AI_* variable for
-- the policy), so existing sites keep their behaviour.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS agent_settings jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(agent_settings) = 'object');

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS agent_settings;

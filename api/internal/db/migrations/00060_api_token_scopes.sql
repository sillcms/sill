-- +goose Up
-- token_last4 is empty for tokens made before it existed: only their hash is known.
-- scopes NULL keeps the owner's full role; a list narrows it to those capabilities.
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS token_prefix text NOT NULL DEFAULT 'cms_';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS token_last4 text NOT NULL DEFAULT '';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS access text NOT NULL DEFAULT 'read_write'
    CHECK (access IN ('read', 'read_write'));
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS scopes text[];

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN IF EXISTS scopes;
ALTER TABLE api_tokens DROP COLUMN IF EXISTS access;
ALTER TABLE api_tokens DROP COLUMN IF EXISTS token_last4;
ALTER TABLE api_tokens DROP COLUMN IF EXISTS token_prefix;

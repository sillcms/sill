-- +goose Up
-- A share link made with a personal API token or an OAuth app ends when that
-- credential does. These columns have no foreign keys: deleting a credential
-- must leave the link listed, with its open check treating it as turned off.
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS creator_api_token_id uuid;
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS creator_oauth_family_id uuid;

-- +goose Down
ALTER TABLE preview_links DROP COLUMN IF EXISTS creator_oauth_family_id;
ALTER TABLE preview_links DROP COLUMN IF EXISTS creator_api_token_id;

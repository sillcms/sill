-- +goose Up
-- A share link made with a personal API token or an OAuth app ends when that
-- credential does. These columns have no foreign keys: deleting a credential
-- must leave the link listed, with its open check treating it as turned off.
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS creator_api_token_id uuid;
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS creator_oauth_family_id uuid;
CREATE INDEX IF NOT EXISTS preview_links_creator_api_token_id ON preview_links (creator_api_token_id);
CREATE INDEX IF NOT EXISTS preview_links_creator_oauth_family_id ON preview_links (creator_oauth_family_id);

-- +goose Down
DROP INDEX IF EXISTS preview_links_creator_oauth_family_id;
DROP INDEX IF EXISTS preview_links_creator_api_token_id;
ALTER TABLE preview_links DROP COLUMN IF EXISTS creator_oauth_family_id;
ALTER TABLE preview_links DROP COLUMN IF EXISTS creator_api_token_id;

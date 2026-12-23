-- +goose Up
-- The scopes of the API token or app that made a share link, so the link never
-- shows more than that token could. NULL means the link was made without scopes
-- and follows its creator's role.
ALTER TABLE preview_links ADD COLUMN IF NOT EXISTS creator_scopes text[];

-- +goose Down
ALTER TABLE preview_links DROP COLUMN IF EXISTS creator_scopes;

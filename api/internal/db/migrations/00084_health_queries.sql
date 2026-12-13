-- +goose Up
-- pending_since is when a tag's oldest unpublished change was written.
-- changed_at moves forward with every write to the tag; pending_since stays
-- put until a deploy publishes the tag, so the admin health check can date the
-- oldest change the static site is missing.
ALTER TABLE pending_publish_tags ADD COLUMN IF NOT EXISTS pending_since timestamptz;
UPDATE pending_publish_tags SET pending_since = changed_at WHERE pending_since IS NULL;
ALTER TABLE pending_publish_tags ALTER COLUMN pending_since SET DEFAULT now();
ALTER TABLE pending_publish_tags ALTER COLUMN pending_since SET NOT NULL;

-- static_build marks deploys that ran the static site build, so the sitemap
-- status reports the last build that wrote a sitemap, not the last
-- server-mode publish.
ALTER TABLE deploys ADD COLUMN IF NOT EXISTS static_build boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS deploys_static_built ON deploys (finished_at) WHERE status = 'succeeded' AND static_build;

-- +goose Down
DROP INDEX IF EXISTS deploys_static_built;
ALTER TABLE deploys DROP COLUMN IF EXISTS static_build;
ALTER TABLE pending_publish_tags DROP COLUMN IF EXISTS pending_since;

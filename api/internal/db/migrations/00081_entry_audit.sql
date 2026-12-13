-- +goose Up
-- Who created, last published and last scheduled an entry, for the admin
-- entry detail. updated_by is from 00072 and a draft's scheduler from 00024.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS created_by uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS published_by uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS scheduled_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS entries_created_by ON entries (created_by);
CREATE INDEX IF NOT EXISTS entries_published_by ON entries (published_by);
CREATE INDEX IF NOT EXISTS entries_scheduled_by ON entries (scheduled_by);
-- The API token or OAuth app a draft was scheduled through, so the scheduled
-- publication is recorded as that agent's, like updated_by_agent.
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS scheduled_by_agent text NOT NULL DEFAULT '';

-- A revision's note and actor_type belong to the save that replaced it, like
-- its author_id. Revisions written before this migration count as a person's.
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS note text NOT NULL DEFAULT '';
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS actor_type text NOT NULL DEFAULT 'person';
ALTER TABLE entry_revisions DROP CONSTRAINT IF EXISTS entry_revisions_actor_type_check;
ALTER TABLE entry_revisions ADD CONSTRAINT entry_revisions_actor_type_check CHECK (actor_type IN ('person', 'agent'));

-- +goose Down
ALTER TABLE entry_revisions DROP CONSTRAINT IF EXISTS entry_revisions_actor_type_check;
ALTER TABLE entry_revisions DROP COLUMN IF EXISTS actor_type;
ALTER TABLE entry_revisions DROP COLUMN IF EXISTS note;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS scheduled_by_agent;
DROP INDEX IF EXISTS entries_scheduled_by;
DROP INDEX IF EXISTS entries_published_by;
DROP INDEX IF EXISTS entries_created_by;
ALTER TABLE entries DROP COLUMN IF EXISTS scheduled_by;
ALTER TABLE entries DROP COLUMN IF EXISTS published_by;
ALTER TABLE entries DROP COLUMN IF EXISTS created_by;

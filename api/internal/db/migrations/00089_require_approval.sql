-- +goose Up
-- With require_approval on, an entry goes live only with an approved review of
-- its current version and terms_version. terms_version counts changes to the
-- entry's term set, which leave entries.version alone so a tag edit doesn't
-- cancel a scheduled change or stale an open editor.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS require_approval boolean NOT NULL DEFAULT false;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS terms_version integer NOT NULL DEFAULT 0;
ALTER TABLE entry_reviews ADD COLUMN IF NOT EXISTS approved_terms_version integer;
ALTER TABLE entry_reviews ADD COLUMN IF NOT EXISTS overridden_by uuid REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE entry_reviews ADD COLUMN IF NOT EXISTS overridden_at timestamptz;
CREATE INDEX IF NOT EXISTS entry_reviews_overridden_by ON entry_reviews (overridden_by);

-- The users who saved the entry, its working draft or its terms since its
-- content last went live. None of them may approve or request changes.
CREATE TABLE IF NOT EXISTS entry_review_editors (
    entry_id uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    user_id  uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (entry_id, user_id)
);
CREATE INDEX IF NOT EXISTS entry_review_editors_user_id ON entry_review_editors (user_id);

-- Work saved before this migration is not live yet when the entry is not
-- published, or when it sits in a working draft. Its creator and last editors
-- count as editors of it. A live entry without a draft has nothing pending.
INSERT INTO entry_review_editors (entry_id, user_id)
SELECT id, created_by FROM entries WHERE status <> 'published' AND created_by IS NOT NULL
UNION
SELECT id, updated_by FROM entries WHERE status <> 'published' AND updated_by IS NOT NULL
UNION
SELECT entry_id, updated_by FROM entry_drafts WHERE updated_by IS NOT NULL
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS entry_review_editors;
DROP INDEX IF EXISTS entry_reviews_overridden_by;
ALTER TABLE entry_reviews DROP COLUMN IF EXISTS overridden_at;
ALTER TABLE entry_reviews DROP COLUMN IF EXISTS overridden_by;
ALTER TABLE entry_reviews DROP COLUMN IF EXISTS approved_terms_version;
ALTER TABLE entries DROP COLUMN IF EXISTS terms_version;
ALTER TABLE site_settings DROP COLUMN IF EXISTS require_approval;

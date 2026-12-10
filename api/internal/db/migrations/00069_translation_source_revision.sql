-- +goose Up
-- The source as it was when a translation was last brought up to date, kept
-- on the translation because source revisions are pruned and autosaves skip them.
-- source_cover_media_id is only compared, never joined, so it has no foreign key.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_version integer;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_title text;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_body jsonb;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_seo jsonb;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_excerpt text;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_cover_media_id uuid;

-- Every change to the live source flags its translations, so an unflagged
-- translation is up to date with the live source as it is now. A source's
-- working draft is left out: the translation has not caught up with it yet.
UPDATE entries t SET source_version = s.version, source_title = s.title, source_body = s.body,
    source_seo = s.seo, source_excerpt = s.excerpt, source_cover_media_id = s.cover_media_id
FROM entries s
JOIN languages l ON l.code = s.lang AND l.is_default
WHERE s.translation_group = t.translation_group AND s.id <> t.id
    AND t.source_seo IS NULL AND t.source_changed IS NOT TRUE;

-- +goose Down
ALTER TABLE entries DROP COLUMN IF EXISTS source_cover_media_id;
ALTER TABLE entries DROP COLUMN IF EXISTS source_excerpt;
ALTER TABLE entries DROP COLUMN IF EXISTS source_seo;
ALTER TABLE entries DROP COLUMN IF EXISTS source_body;
ALTER TABLE entries DROP COLUMN IF EXISTS source_title;
ALTER TABLE entries DROP COLUMN IF EXISTS source_version;

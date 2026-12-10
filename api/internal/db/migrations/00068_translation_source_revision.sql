-- +goose Up
-- The source as it was when a translation was last brought up to date, kept
-- on the translation because source revisions are pruned and autosaves skip them.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_version integer;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_title text;
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_body jsonb;

-- Every source change flags its translations, so an unflagged translation is
-- up to date with the source as it is now.
UPDATE entries t SET source_version = s.version, source_title = s.title, source_body = s.body
FROM entries s
JOIN languages l ON l.code = s.lang AND l.is_default
WHERE s.translation_group = t.translation_group AND s.id <> t.id
    AND t.source_version IS NULL AND t.source_changed IS NOT TRUE;

-- +goose Down
ALTER TABLE entries DROP COLUMN IF EXISTS source_body;
ALTER TABLE entries DROP COLUMN IF EXISTS source_title;
ALTER TABLE entries DROP COLUMN IF EXISTS source_version;

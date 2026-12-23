-- +goose Up
-- A release pin is the type, language and slug it publishes, still when the
-- entry's working draft moves on.
ALTER TABLE release_entries ADD COLUMN IF NOT EXISTS type text;
ALTER TABLE release_entries ADD COLUMN IF NOT EXISTS lang text;
UPDATE release_entries re
SET type = coalesce(d.type, e.type), lang = coalesce(d.lang, e.lang)
FROM entries e
LEFT JOIN entry_drafts d ON d.entry_id = e.id
WHERE re.entry_id = e.id;
ALTER TABLE release_entries ALTER COLUMN type SET NOT NULL;
ALTER TABLE release_entries ALTER COLUMN lang SET NOT NULL;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'release_entries_type_check' AND conrelid = 'release_entries'::regclass) THEN
        ALTER TABLE release_entries ADD CONSTRAINT release_entries_type_check CHECK (type IN ('post', 'page'));
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'release_entries_lang_fkey' AND conrelid = 'release_entries'::regclass) THEN
        ALTER TABLE release_entries ADD CONSTRAINT release_entries_lang_fkey FOREIGN KEY (lang) REFERENCES languages (code);
    END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS release_entries_lang ON release_entries (lang);

-- +goose Down
DROP INDEX IF EXISTS release_entries_lang;
ALTER TABLE release_entries DROP CONSTRAINT IF EXISTS release_entries_lang_fkey;
ALTER TABLE release_entries DROP CONSTRAINT IF EXISTS release_entries_type_check;
ALTER TABLE release_entries DROP COLUMN IF EXISTS lang;
ALTER TABLE release_entries DROP COLUMN IF EXISTS type;

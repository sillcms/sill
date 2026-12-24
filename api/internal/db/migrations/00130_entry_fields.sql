-- +goose Up
-- Custom field values, by field key. The content model in code decides which
-- types and fields exist, so the type checks go.
ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_type_check;
ALTER TABLE entry_drafts DROP CONSTRAINT IF EXISTS entry_drafts_type_check;

-- fields_text is the text of the searchable fields and fields_admin_text that
-- of the ones only the admin may show. The API writes both with fields, since
-- only it knows which fields are searchable.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS fields jsonb NOT NULL DEFAULT '{}';
ALTER TABLE entries ADD COLUMN IF NOT EXISTS fields_text text NOT NULL DEFAULT '';
ALTER TABLE entries ADD COLUMN IF NOT EXISTS fields_admin_text text NOT NULL DEFAULT '';
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_fields jsonb NOT NULL DEFAULT '{}';
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS fields jsonb NOT NULL DEFAULT '{}';
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS fields jsonb NOT NULL DEFAULT '{}';
ALTER TABLE release_entries ADD COLUMN IF NOT EXISTS fields jsonb NOT NULL DEFAULT '{}';

-- The type an entry had when a revision was saved (fields_type), or when a
-- translation recorded it as its source (source_type). It can change
-- afterwards, and only the old one says what the values mean and which of them
-- are admin-only.
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS fields_type text NOT NULL DEFAULT '';
ALTER TABLE entries ADD COLUMN IF NOT EXISTS source_type text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS entries_fields ON entries USING gin (fields jsonb_path_ops);

-- The search vector gains fields_text. Replacing the generated column rewrites
-- the table once; an entry without custom fields gets the vector it had.
DROP INDEX IF EXISTS entries_search;
ALTER TABLE entries DROP COLUMN IF EXISTS search;
ALTER TABLE entries ADD COLUMN search tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector(entry_search_config(lang), title), 'A') ||
    setweight(to_tsvector(entry_search_config(lang), entry_plain_text(body)), 'B') ||
    setweight(to_tsvector(entry_search_config(lang), fields_text), 'C')
) STORED;
CREATE INDEX entries_search ON entries USING gin (search) WHERE status = 'published';

-- The keys each declared type stores a media field under. The API writes a row
-- per type when it starts, since only the code knows which fields hold a file.
CREATE TABLE IF NOT EXISTS media_field_keys (
    type text   PRIMARY KEY,
    keys text[] NOT NULL
);

-- A file named by a media field counts as used. The field stores the file's id.
-- Until the API has written the type's keys, any field with the id of a live
-- file counts: a use too many is safer than one that is missed.
ALTER TABLE media_references DROP CONSTRAINT IF EXISTS media_references_slot_check;
ALTER TABLE media_references ADD CONSTRAINT media_references_slot_check
    CHECK (slot IN ('cover', 'body', 'share_image', 'field'));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_refresh_fields(p_entry uuid, p_draft boolean, p_type text, p_fields jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    media_keys text[] := (SELECT keys FROM media_field_keys WHERE type = p_type);
BEGIN
    DELETE FROM media_references WHERE entry_id = p_entry AND in_draft = p_draft AND slot = 'field';
    INSERT INTO media_references (media_id, entry_id, in_draft, slot)
    SELECT m.id, p_entry, p_draft, 'field' FROM media m
    WHERE m.status = 'live' AND m.id = ANY (ARRAY(
        SELECT f.value::uuid FROM jsonb_each_text(p_fields) AS f
        WHERE (media_keys IS NULL OR f.key = ANY (media_keys))
            AND f.value ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'))
    ON CONFLICT DO NOTHING;
END
$$;
-- +goose StatementEnd

-- The older refresh replaces every row of the entry, so it now leaves the
-- field rows to the function above.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_refresh(p_entry uuid, p_draft boolean, p_cover uuid, p_body jsonb, p_seo jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    body_keys  text[] := media_reference_keys(p_body::text);
    share_keys text[] := media_reference_keys(COALESCE(p_seo->>'og_image', ''));
BEGIN
    DELETE FROM media_references WHERE entry_id = p_entry AND in_draft = p_draft AND slot <> 'field';
    INSERT INTO media_references (media_id, entry_id, in_draft, slot)
    SELECT m.id, p_entry, p_draft, 'cover' FROM media m WHERE m.id = p_cover AND m.status = 'live'
    UNION
    SELECT m.id, p_entry, p_draft, 'body' FROM media m
    WHERE m.storage_key = ANY (body_keys) AND m.status = 'live'
    UNION
    SELECT m.id, p_entry, p_draft, 'share_image' FROM media m
    WHERE m.storage_key = ANY (share_keys) AND m.status = 'live'
    ON CONFLICT DO NOTHING;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_fields_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.fields = NEW.fields AND OLD.type = NEW.type THEN
        RETURN NULL;
    END IF;
    IF TG_TABLE_NAME = 'entries' THEN
        PERFORM media_references_refresh_fields(NEW.id, false, NEW.type, NEW.fields);
    ELSE
        PERFORM media_references_refresh_fields(NEW.entry_id, true, NEW.type, NEW.fields);
    END IF;
    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS media_references_entry_fields_sync ON entries;
CREATE TRIGGER media_references_entry_fields_sync AFTER INSERT OR UPDATE OF fields, type ON entries
    FOR EACH ROW EXECUTE FUNCTION media_references_fields_sync();
DROP TRIGGER IF EXISTS media_references_draft_fields_sync ON entry_drafts;
CREATE TRIGGER media_references_draft_fields_sync AFTER INSERT OR UPDATE OF fields, type ON entry_drafts
    FOR EACH ROW EXECUTE FUNCTION media_references_fields_sync();

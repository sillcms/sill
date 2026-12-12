-- +goose Up
-- media_references records which entries use which file, so the media library
-- can count uses and find unused files without scanning every body. A row is
-- one use: the entry's live row (in_draft false) or its saved draft (in_draft
-- true) shows the file as its cover, in its body or as its share image.
-- Triggers on entries and entry_drafts rewrite an entry's rows in the same
-- transaction as every write, so no write path can leave them stale.
CREATE TABLE IF NOT EXISTS media_references (
    media_id uuid    NOT NULL REFERENCES media (id) ON DELETE CASCADE,
    entry_id uuid    NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    in_draft boolean NOT NULL,
    slot     text    NOT NULL CHECK (slot IN ('cover', 'body', 'share_image')),
    PRIMARY KEY (media_id, entry_id, in_draft, slot)
);
CREATE INDEX IF NOT EXISTS media_references_entry_id ON media_references (entry_id);

-- media_reference_keys returns the storage keys of the /media/ paths in t. A
-- key ends at the first character that cannot be part of one (a quote, space,
-- bracket, query or fragment), and a trailing full stop is dropped.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_reference_keys(t text) RETURNS SETOF text
LANGUAGE sql IMMUTABLE AS $$
    SELECT DISTINCT rtrim(m[1], '.') FROM regexp_matches(t, '/media/([A-Za-z0-9._~/-]+)', 'g') AS m
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_refresh(p_entry uuid, p_draft boolean, p_cover uuid, p_body jsonb, p_seo jsonb)
RETURNS void LANGUAGE sql AS $$
    DELETE FROM media_references WHERE entry_id = p_entry AND in_draft = p_draft;
    INSERT INTO media_references (media_id, entry_id, in_draft, slot)
    SELECT m.id, p_entry, p_draft, 'cover' FROM media m WHERE m.id = p_cover
    UNION
    SELECT m.id, p_entry, p_draft, 'body' FROM media m
    WHERE m.storage_key IN (SELECT media_reference_keys(p_body::text))
    UNION
    SELECT m.id, p_entry, p_draft, 'share_image' FROM media m
    WHERE m.storage_key IN (SELECT media_reference_keys(COALESCE(p_seo->>'og_image', '')))
    ON CONFLICT DO NOTHING;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_entry_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM media_references_refresh(NEW.id, false, NEW.cover_media_id, NEW.body, NEW.seo);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_draft_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM media_references WHERE entry_id = OLD.entry_id AND in_draft;
        RETURN NULL;
    END IF;
    PERFORM media_references_refresh(NEW.entry_id, true, NEW.cover_media_id, NEW.body, NEW.seo);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS media_references_entry_sync ON entries;
CREATE TRIGGER media_references_entry_sync AFTER INSERT OR UPDATE OF body, seo, cover_media_id ON entries
    FOR EACH ROW EXECUTE FUNCTION media_references_entry_sync();
DROP TRIGGER IF EXISTS media_references_draft_sync ON entry_drafts;
CREATE TRIGGER media_references_draft_sync AFTER INSERT OR UPDATE OF body, seo, cover_media_id OR DELETE ON entry_drafts
    FOR EACH ROW EXECUTE FUNCTION media_references_draft_sync();

-- Backfill from the entries and drafts already saved. Refresh replaces an
-- entry's rows, so a rerun after a partial failure gives the same result.
SELECT media_references_refresh(id, false, cover_media_id, body, seo) FROM entries;
SELECT media_references_refresh(entry_id, true, cover_media_id, body, seo) FROM entry_drafts;

-- +goose Down
DROP TRIGGER IF EXISTS media_references_draft_sync ON entry_drafts;
DROP TRIGGER IF EXISTS media_references_entry_sync ON entries;
DROP FUNCTION IF EXISTS media_references_draft_sync();
DROP FUNCTION IF EXISTS media_references_entry_sync();
DROP FUNCTION IF EXISTS media_references_refresh(uuid, boolean, uuid, jsonb, jsonb);
DROP FUNCTION IF EXISTS media_reference_keys(text);
DROP TABLE IF EXISTS media_references;

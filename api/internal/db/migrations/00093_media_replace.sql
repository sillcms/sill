-- +goose Up
-- A replaced file is stored under <id>-<n>.<ext>, and entries saved before the
-- replace still link <id>.<ext> or an earlier <id>-<n>.<ext>. Every one of
-- those keys names the same media row, so the usage index matches the media
-- id in the file name as well as the exact current storage_key.

-- media_reference_ids returns the media ids of the storage keys that follow
-- /media/ in t, in the shapes media_reference_keys reads (see 00083) plus the
-- -<n> a replace adds, written without leading zeros as media.FileID reads it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_reference_ids(t text) RETURNS uuid[]
LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE(array_agg(DISTINCT m[1]::uuid), '{}')
    FROM regexp_matches(t,
        '/media/[0-9]{4}/[0-9]{2}/(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/)?([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:-[1-9][0-9]{0,8})?\.(?:jpg|png|gif|webp|avif|pdf)',
        'g') AS m
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_refresh(p_entry uuid, p_draft boolean, p_cover uuid, p_body jsonb, p_seo jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    body_ids   uuid[] := media_reference_ids(p_body::text);
    body_keys  text[] := media_reference_keys(p_body::text);
    share_ids  uuid[] := media_reference_ids(COALESCE(p_seo->>'og_image', ''));
    share_keys text[] := media_reference_keys(COALESCE(p_seo->>'og_image', ''));
BEGIN
    DELETE FROM media_references WHERE entry_id = p_entry AND in_draft = p_draft;
    INSERT INTO media_references (media_id, entry_id, in_draft, slot)
    SELECT m.id, p_entry, p_draft, 'cover' FROM media m WHERE m.id = p_cover AND m.status = 'live'
    UNION
    SELECT m.id, p_entry, p_draft, 'body' FROM media m
    WHERE (m.id = ANY (body_ids) OR m.storage_key = ANY (body_keys)) AND m.status = 'live'
    UNION
    SELECT m.id, p_entry, p_draft, 'share_image' FROM media m
    WHERE (m.id = ANY (share_ids) OR m.storage_key = ANY (share_keys)) AND m.status = 'live'
    ON CONFLICT DO NOTHING;
END
$$;
-- +goose StatementEnd

-- media_replaced_objects holds the earlier object of each replaced file until
-- it is deleted from storage and purged. The replace writes the row in its own
-- transaction, so a failed delete or a crash after the commit leaves the row
-- for the media cleanup job to retry.
CREATE TABLE IF NOT EXISTS media_replaced_objects (
    storage_key text        PRIMARY KEY,
    media_id    uuid        NOT NULL,
    replaced_at timestamptz NOT NULL DEFAULT now()
);

-- media_past_keys keeps each earlier key of a replaced file with that file's
-- natural size. An image an entry saved at exactly that size, the size the
-- picker inserted, takes the new file's size when its link is moved to the
-- current key; any other saved size is the editor's and stays.
CREATE TABLE IF NOT EXISTS media_past_keys (
    storage_key text PRIMARY KEY,
    media_id    uuid NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    width       int,
    height      int
);
CREATE INDEX IF NOT EXISTS media_past_keys_media_id ON media_past_keys (media_id);

-- Rebuild the index from the entries and drafts already saved.
SELECT media_references_refresh(id, false, cover_media_id, body, seo) FROM entries;
SELECT media_references_refresh(entry_id, true, cover_media_id, body, seo) FROM entry_drafts;

-- +goose Down
DROP TABLE IF EXISTS media_past_keys;
DROP TABLE IF EXISTS media_replaced_objects;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION media_references_refresh(p_entry uuid, p_draft boolean, p_cover uuid, p_body jsonb, p_seo jsonb)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    body_keys  text[] := media_reference_keys(p_body::text);
    share_keys text[] := media_reference_keys(COALESCE(p_seo->>'og_image', ''));
BEGIN
    DELETE FROM media_references WHERE entry_id = p_entry AND in_draft = p_draft;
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

DROP FUNCTION IF EXISTS media_reference_ids(text);

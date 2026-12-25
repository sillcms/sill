-- +goose Up
-- entry_links records the links in an entry's body, so the admin can say where
-- an entry links to and what links to it without scanning every body. A row is
-- one link of the entry's live row (in_draft false) or of its saved draft
-- (in_draft true). Menu items, reference fields and URL fields have no rows
-- here: menu_items.entry_id, menu_items.url and entries.fields hold those links.
-- Triggers on entries and entry_drafts rewrite an entry's rows in the same
-- transaction as every write, so no write path can leave them stale.
CREATE TABLE IF NOT EXISTS entry_links (
    entry_id  uuid    NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    in_draft  boolean NOT NULL,
    -- position is the link's place in reading order, from 1, and block the
    -- index in the body of the top-level block that holds it, from 0.
    position  integer NOT NULL,
    block     integer NOT NULL,
    href      text    NOT NULL,
    -- key is entry_link_key(href).
    key       text,
    link_text text    NOT NULL,
    PRIMARY KEY (entry_id, in_draft, position)
);
-- Addresses can be longer than an index row may be, so the index holds the
-- start and a query compares the whole key as well.
CREATE INDEX IF NOT EXISTS entry_links_key ON entry_links (left(key, 500));

-- deleted_entries keeps the address and the deletion date of every deleted
-- entry, for the links that still point at it, and its author, who may see them.
CREATE TABLE IF NOT EXISTS deleted_entries (
    entry_id   uuid        PRIMARY KEY,
    type       text        NOT NULL,
    lang       text        NOT NULL,
    slug       text        NOT NULL,
    author_id  uuid,
    deleted_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS deleted_entries_address ON deleted_entries (type, lang, slug, deleted_at DESC);

-- entry_link_index holds one row once the job that indexes the entries saved
-- before this table existed has started: after_id is the last entry it
-- finished, and done_at is set when none is left.
CREATE TABLE IF NOT EXISTS entry_link_index (
    id       boolean     PRIMARY KEY DEFAULT true CHECK (id),
    after_id uuid        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    done_at  timestamptz
);

-- entry_link_key is what links to one address have in common, whatever query or
-- fragment they add: the path of a site path, and //host/path of an http(s)
-- address. It is NULL for any other href, and for one with a space or control
-- character, which the site does not render as a link. Runs of slashes count as
-- one, as in redirects.CleanPath.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_link_key(href text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN href ~ '[[:space:][:cntrl:]]' THEN NULL
        WHEN href ~ '^/([^/\\]|$)' THEN
            regexp_replace(regexp_replace(href, '[?#].*$', ''), '(/|\\|%2[Ff]|%5[Cc])+', '/', 'g')
        WHEN href ~* '^https?://[^/?#\\]' THEN
            '//' || lower(substring(href from '^[^:]+://([^/?#\\]+)')) || regexp_replace(
                '/' || regexp_replace(substring(href from '^[^:]+://[^/?#\\]+(.*)$'), '[?#].*$', ''),
                '(/|\\|%2[Ff]|%5[Cc])+', '/', 'g')
    END
$$;
-- +goose StatementEnd

-- entry_body_links lists the links the public site can render from a body, in
-- reading order: link marks in text blocks, buttons, and the cards, logos and
-- buttons of page sections. A new block or section with a link needs a branch
-- here, as entry_plain_text needs one for its text. Every path is lax, so a
-- body in a shape the API does not accept gives fewer links and never an error.
-- A text block can hold tens of thousands of links and pieces of text, so the
-- text of each mark is put together once, and only from the 300 characters of a
-- piece that can be kept. Those arrays are read with jsonb_array_elements,
-- because the time jsonb_path_query takes grows with the square of its results.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_body_links(body jsonb)
RETURNS TABLE (pos integer, block integer, href text, link_text text)
LANGUAGE sql IMMUTABLE AS $$
    SELECT (row_number() OVER (ORDER BY b.n, p.part, p.n, l.n))::integer, (b.n - 1)::integer,
        l.href, left(l.link_text, 300)
    FROM jsonb_path_query(body, '$[*]') WITH ORDINALITY AS b (v, n)
    CROSS JOIN LATERAL (
        SELECT 1 AS part, 1 AS n, b.v AS v WHERE b.v->>'_type' IN ('block', 'button')
        UNION ALL
        SELECT 1, i.n, i.v FROM jsonb_path_query(b.v, '$.columns[*].blocks[*]') WITH ORDINALITY AS i (v, n)
            WHERE b.v->>'_type' = 'sectionColumns' AND i.v->>'_type' IN ('block', 'button')
        UNION ALL
        SELECT 1, i.n, i.v FROM jsonb_path_query(b.v, '$.items[*].answer[*]') WITH ORDINALITY AS i (v, n)
            WHERE b.v->>'_type' = 'sectionFaq' AND i.v->>'_type' = 'block'
        UNION ALL
        SELECT 1, i.n, i.v - '_type' FROM jsonb_path_query(b.v, '$.cards[*] ? (@.type() == "object")') WITH ORDINALITY AS i (v, n)
            WHERE b.v->>'_type' = 'sectionCards'
        UNION ALL
        SELECT 1, i.n, i.v - '_type' FROM jsonb_path_query(b.v, '$.logos[*] ? (@.type() == "object")') WITH ORDINALITY AS i (v, n)
            WHERE b.v->>'_type' = 'sectionLogos'
        UNION ALL
        SELECT 2, i.n, i.v - '_type' FROM jsonb_path_query(b.v, '$.buttons[*] ? (@.type() == "object")') WITH ORDINALITY AS i (v, n)
            WHERE b.v->>'_type' IN ('sectionHero', 'sectionCards', 'sectionFaq')
        UNION ALL
        SELECT 2, 1, i.v - '_type' FROM jsonb_path_query(b.v, '$.button ? (@.type() == "object")') AS i (v)
            WHERE b.v->>'_type' = 'sectionCta'
    ) p
    CROSS JOIN LATERAL (
        (WITH defs AS MATERIALIZED (
            SELECT d.n, d.v->>'_key' AS key, d.v->>'href' AS href
            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p.v->'markDefs') = 'array' THEN p.v->'markDefs' END) WITH ORDINALITY AS d (v, n)
            WHERE p.v->>'_type' = 'block' AND d.v->>'_type' = 'link'
        ), pieces AS MATERIALIZED (
            SELECT c.n, left(c.v->>'text', 300) AS piece, CASE WHEN jsonb_typeof(c.v->'marks') = 'array' THEN c.v->'marks' END AS marks
            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(p.v->'children') = 'array' THEN p.v->'children' END) WITH ORDINALITY AS c (v, n)
            WHERE EXISTS (SELECT 1 FROM defs)
        ), used AS MATERIALIZED (
            SELECT DISTINCT c.n, m.key FROM pieces c CROSS JOIN LATERAL jsonb_array_elements_text(c.marks) AS m (key)
            WHERE m.key IN (SELECT key FROM defs)
        )
        SELECT d.n, d.href, t.link_text FROM defs d JOIN (
            SELECT u.key, string_agg(c.piece, '' ORDER BY c.n) AS link_text FROM used u JOIN pieces c USING (n) GROUP BY u.key
        ) t USING (key))
        UNION ALL
        SELECT 1, p.v->>'href', COALESCE(p.v->>'text', p.v->>'linkLabel', p.v->>'title', p.v->>'alt', '')
        WHERE p.v->>'_type' IS DISTINCT FROM 'block'
    ) l
    -- A mark no text uses has no text, and the site renders no other address.
    WHERE l.link_text IS NOT NULL AND (entry_link_key(l.href) IS NOT NULL OR l.href ~* '^mailto:.')
$$;
-- +goose StatementEnd

-- entry_links_refresh makes one entry's or draft's rows match its body. A save
-- that leaves a link as it was writes nothing for it. PostgreSQL guesses many
-- more rows than a body holds, and with jit on it would compile the query at
-- every save, which takes far longer than running it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_links_refresh(p_entry uuid, p_draft boolean, p_body jsonb)
RETURNS void LANGUAGE plpgsql SET jit = off AS $$
BEGIN
    WITH found AS MATERIALIZED (
        SELECT f.pos, f.block, f.href, f.link_text FROM entry_body_links(p_body) f
    ), written AS (
        INSERT INTO entry_links AS l (entry_id, in_draft, position, block, href, key, link_text)
        SELECT p_entry, p_draft, f.pos, f.block, f.href, entry_link_key(f.href), f.link_text FROM found f
        ON CONFLICT (entry_id, in_draft, position) DO UPDATE
            SET block = EXCLUDED.block, href = EXCLUDED.href, key = EXCLUDED.key, link_text = EXCLUDED.link_text
            WHERE (l.block, l.href, l.link_text) IS DISTINCT FROM (EXCLUDED.block, EXCLUDED.href, EXCLUDED.link_text)
    )
    DELETE FROM entry_links WHERE entry_id = p_entry AND in_draft = p_draft
        AND position > (SELECT count(*) FROM found);
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_links_entry_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.body IS NOT DISTINCT FROM NEW.body THEN
        RETURN NULL;
    END IF;
    PERFORM entry_links_refresh(NEW.id, false, NEW.body);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_links_draft_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM entry_links WHERE entry_id = OLD.entry_id AND in_draft;
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' AND OLD.body IS NOT DISTINCT FROM NEW.body THEN
        RETURN NULL;
    END IF;
    PERFORM entry_links_refresh(NEW.entry_id, true, NEW.body);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deleted_entries_record() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO deleted_entries (entry_id, type, lang, slug, author_id) VALUES (OLD.id, OLD.type, OLD.lang, OLD.slug, OLD.author_id)
    ON CONFLICT (entry_id) DO UPDATE SET type = EXCLUDED.type, lang = EXCLUDED.lang, slug = EXCLUDED.slug, author_id = EXCLUDED.author_id, deleted_at = now();
    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS entry_links_entry_sync ON entries;
CREATE TRIGGER entry_links_entry_sync AFTER INSERT OR UPDATE OF body ON entries
    FOR EACH ROW EXECUTE FUNCTION entry_links_entry_sync();
DROP TRIGGER IF EXISTS entry_links_draft_sync ON entry_drafts;
CREATE TRIGGER entry_links_draft_sync AFTER INSERT OR UPDATE OF body OR DELETE ON entry_drafts
    FOR EACH ROW EXECUTE FUNCTION entry_links_draft_sync();
DROP TRIGGER IF EXISTS deleted_entries_record ON entries;
CREATE TRIGGER deleted_entries_record AFTER DELETE ON entries
    FOR EACH ROW EXECUTE FUNCTION deleted_entries_record();

-- +goose Down
DROP TRIGGER IF EXISTS deleted_entries_record ON entries;
DROP TRIGGER IF EXISTS entry_links_draft_sync ON entry_drafts;
DROP TRIGGER IF EXISTS entry_links_entry_sync ON entries;
DROP FUNCTION IF EXISTS deleted_entries_record();
DROP FUNCTION IF EXISTS entry_links_draft_sync();
DROP FUNCTION IF EXISTS entry_links_entry_sync();
DROP FUNCTION IF EXISTS entry_links_refresh(uuid, boolean, jsonb);
DROP FUNCTION IF EXISTS entry_body_links(jsonb);
DROP FUNCTION IF EXISTS entry_link_key(text);
DROP TABLE IF EXISTS entry_link_index;
DROP TABLE IF EXISTS deleted_entries;
DROP TABLE IF EXISTS entry_links;

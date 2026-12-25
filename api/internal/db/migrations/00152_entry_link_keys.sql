-- +goose Up
-- The index holds the md5 of the whole key, because addresses can be longer than
-- an index row may be. A hash index gets slow when many links have one address.
CREATE INDEX IF NOT EXISTS entry_links_key_md5 ON entry_links (md5(key));
DROP INDEX IF EXISTS entry_links_key;

-- entry_link_slashes writes path as a browser sends it, with a backslash as a
-- slash, and every run of slashes as one, as redirects.CleanPath does. A path
-- with a ".." segment keeps its runs: the front door resolves ".." before it
-- joins slashes, so that "/blog//../x" and "/blog/%2F/../x" are "/blog/x" and
-- not "/x". The API does both to a key.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_link_slashes(path text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
    -- The front door leaves escaped tabs and line breaks out of a segment. What
    -- is left of "/%09/x" must not start with "//", which is another host.
    SELECT CASE WHEN p ~* '/(\.|%2e){2}(/|$)' THEN regexp_replace(p, '^/+', '/')
        ELSE regexp_replace(p, '(/|%2[Ff]|%5[Cc])+', '/', 'g') END
    FROM (SELECT regexp_replace(replace(path, '\', '/'), '%0[9AaDd]', '', 'g') AS p) AS sent
$$;
-- +goose StatementEnd

-- A save and the background job leave the key of an unchanged link as it is.
UPDATE entry_links SET key = entry_link_key(href) WHERE key IS DISTINCT FROM entry_link_key(href);

-- entry_body_links as 00149 has it, but the text of a mark takes no more pieces
-- once it has 300 characters, so that a save needs less temporary space.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_body_links(body jsonb)
RETURNS TABLE (pos integer, block integer, href text, link_text text)
LANGUAGE sql IMMUTABLE AS $$
    SELECT f.pos, f.block, f.href,
        CASE WHEN sum(octet_length(f.link_text)) OVER (ORDER BY f.pos) <= 262144 THEN f.link_text ELSE '' END
    FROM (
    SELECT (row_number() OVER (ORDER BY b.n, p.part, p.n, l.first, l.n))::integer AS pos, (b.n - 1)::integer AS block,
        l.href, left(l.link_text, 300) AS link_text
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
            -- before counts the characters the mark has ahead of this piece,
            -- from lengths alone, so no text is copied to find where to stop.
            SELECT u.n, u.key, sum(u.len) OVER (PARTITION BY u.key ORDER BY u.n) - u.len AS before FROM (
                SELECT DISTINCT c.n, m.key, char_length(c.piece) AS len FROM pieces c CROSS JOIN LATERAL jsonb_array_elements_text(c.marks) AS m (key)
                WHERE m.key IN (SELECT key FROM defs)
            ) u
        )
        SELECT t.first, d.n, d.href, t.link_text FROM defs d JOIN (
            SELECT u.key, min(c.n) AS first, left(string_agg(c.piece, '' ORDER BY c.n), 300) AS link_text FROM used u JOIN pieces c USING (n) WHERE u.before < 300 GROUP BY u.key
        ) t USING (key))
        UNION ALL
        SELECT 1, 1, p.v->>'href', COALESCE(p.v->>'text', p.v->>'linkLabel', p.v->>'title', p.v->>'alt', '')
        WHERE p.v->>'_type' IS DISTINCT FROM 'block'
    ) l
    -- A mark no text uses has no text, and the site renders no other address.
    WHERE l.link_text IS NOT NULL AND (entry_link_key(l.href) IS NOT NULL OR l.href ~* '^mailto:.')
    ) f
$$;
-- +goose StatementEnd

-- +goose Down
-- The index and functions of 00147 and 00149 are not put back.

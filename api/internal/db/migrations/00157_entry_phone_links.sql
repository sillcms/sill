-- +goose Up
-- entry_body_links as 00152 has it, but it lists phone links too.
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
    WHERE l.link_text IS NOT NULL AND (entry_link_key(l.href) IS NOT NULL OR l.href ~* '^(mailto|tel):.')
    ) f
$$;
-- +goose StatementEnd

-- Adds the phone links of the entries and drafts that have one. The locks keep a
-- save of these waiting, so that no list is made from an older body. They are taken
-- as a save takes them, by id and the entry before its draft.
SELECT 1 FROM entries e
WHERE e.body::text ~* '"tel:' OR EXISTS (SELECT 1 FROM entry_drafts d WHERE d.entry_id = e.id AND d.body::text ~* '"tel:')
ORDER BY e.id FOR NO KEY UPDATE;
SELECT entry_links_refresh(id, false, body)
FROM (SELECT id, body FROM entries WHERE body::text ~* '"tel:' ORDER BY id FOR NO KEY UPDATE) e;
SELECT entry_links_refresh(entry_id, true, body)
FROM (SELECT entry_id, body FROM entry_drafts WHERE body::text ~* '"tel:' ORDER BY entry_id FOR NO KEY UPDATE) d;

-- +goose Down
-- The function of 00152 is not put back.

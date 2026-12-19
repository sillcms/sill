-- +goose Up
-- Plain text of a Portable Text body, now with the text of page sections
-- (#682). Each section type lists the fields it indexes: headings, card and
-- quote text, FAQ questions and answers, and the text blocks in columns. A
-- field a section type does not define is never indexed, even when the body
-- stores one. A section hidden on the site is left out entirely, children
-- included, so search never matches or quotes text visitors cannot see.
--
-- A body with no block whose _type starts with "section" runs the old query
-- unchanged, so bodies saved before this migration keep the same text and the
-- stored search vectors need no rewrite. That check is one pass over the
-- blocks, about what the old query costs, and the per-block section query is
-- planned only for bodies that hold a section.
--
-- jit = off: the section query's jsonb_path_query calls are each estimated at
-- 1000 rows, so its plan cost passes jit_above_cost and JIT compilation would
-- add about 10 ms to a call that otherwise takes well under 1 ms.
--
-- Each spec row is: section type, group, item path, field rank, field path.
-- Text is ordered by block, group, item position, field rank, then position,
-- so every FAQ item or card reads whole before the next one.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_plain_text(body jsonb) RETURNS text
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE SET jit = off AS $fn$
BEGIN
    IF NOT jsonb_path_exists(body, 'lax $[*]._type ? (@ starts with "section")') THEN
        RETURN (
            SELECT coalesce(string_agg(span #>> '{}', ' '), '')
            FROM jsonb_path_query(body, 'lax $[*].children[*].text ? (@.type() == "string")') AS span
        );
    END IF;
    RETURN (
        WITH blocks AS MATERIALIZED (
            SELECT block, n, block ->> '_type' AS type
            FROM jsonb_array_elements(CASE WHEN jsonb_typeof(body) = 'array' THEN body ELSE jsonb_build_array(body) END)
                WITH ORDINALITY AS b(block, n)
        ), plain AS (
            SELECT b.n, 0 AS grp, 0::bigint AS item, 0 AS rank, t.n AS pos, t.text
            FROM blocks b
            CROSS JOIN LATERAL jsonb_path_query(b.block, 'lax $.children[*].text') WITH ORDINALITY AS t(text, n)
            WHERE b.block -> 'children' IS NOT NULL
                AND coalesce(b.type, '') NOT IN ('sectionHero', 'sectionColumns', 'sectionCards',
                    'sectionCta', 'sectionFaq', 'sectionQuote', 'sectionLogos')
        ), sections AS (
            SELECT b.n, s.grp, i.n AS item, s.rank, t.n AS pos, t.text
            FROM blocks b
            JOIN (VALUES
                ('sectionHero', 0, '$', 1, '$.heading'),
                ('sectionHero', 0, '$', 2, '$.subheading'),
                ('sectionColumns', 0, '$', 1, '$.columns[*].blocks[*].children[*].text'),
                ('sectionCards', 0, '$', 1, '$.heading'),
                ('sectionCards', 1, '$.cards[*]', 1, '$.title'),
                ('sectionCards', 1, '$.cards[*]', 2, '$.text'),
                ('sectionCta', 0, '$', 1, '$.heading'),
                ('sectionCta', 0, '$', 2, '$.text'),
                ('sectionFaq', 0, '$', 1, '$.heading'),
                ('sectionFaq', 1, '$.items[*]', 1, '$.question'),
                ('sectionFaq', 1, '$.items[*]', 2, '$.answer[*].children[*].text'),
                ('sectionQuote', 0, '$', 1, '$.quote'),
                ('sectionQuote', 0, '$', 2, '$.name'),
                ('sectionQuote', 0, '$', 3, '$.role'),
                ('sectionLogos', 0, '$', 1, '$.heading')
            ) AS s(type, grp, item_path, rank, field_path) ON s.type = b.type
            CROSS JOIN LATERAL jsonb_path_query(b.block, s.item_path::jsonpath) WITH ORDINALITY AS i(item, n)
            CROSS JOIN LATERAL jsonb_path_query(i.item, s.field_path::jsonpath) WITH ORDINALITY AS t(text, n)
            WHERE coalesce(b.block -> 'settings' -> 'hidden', 'false'::jsonb) IS DISTINCT FROM 'true'::jsonb
        )
        SELECT coalesce(string_agg(x.text #>> '{}', ' ' ORDER BY x.n, x.grp, x.item, x.rank, x.pos), '')
        FROM (SELECT * FROM plain UNION ALL SELECT * FROM sections) AS x
        WHERE jsonb_typeof(x.text) = 'string'
    );
END
$fn$;
-- +goose StatementEnd

-- +goose Down
-- Restores the old extractor and rebuilds the stored search vectors with it,
-- the way a rule change does, so vectors never mix the two rules.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_plain_text(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT coalesce(string_agg(span #>> '{}', ' '), '')
    FROM jsonb_path_query(body, 'lax $[*].children[*].text ? (@.type() == "string")') AS span
$$;
-- +goose StatementEnd
-- Only bodies with sections change text. Setting body to itself recomputes the
-- generated search column.
UPDATE entries SET body = body
WHERE jsonb_path_exists(body, 'lax $[*] ? (@._type starts with "section")');

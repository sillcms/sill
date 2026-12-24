-- +goose Up
-- entry_plain_text as in 00110, with every section type kept out of the plain
-- branch: that branch doesn't look at whether a block is hidden, so a section
-- type the spec rows don't list never adds text.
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
                AND NOT starts_with(coalesce(b.type, ''), 'section')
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

-- Writing the body again makes the stored search vector of the entries that
-- hold such a section.
UPDATE entries SET body = body
WHERE jsonb_path_exists(body, 'lax $[*] ? (@._type starts with "section" && exists(@.children)
    && @._type != "sectionHero" && @._type != "sectionColumns" && @._type != "sectionCards"
    && @._type != "sectionCta" && @._type != "sectionFaq" && @._type != "sectionQuote" && @._type != "sectionLogos")');

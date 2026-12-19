-- +goose Up
-- Plain text of a Portable Text body, now with the text of page sections
-- (#682): headings, card and quote text, FAQ questions and answers, and the
-- text blocks in columns. A section hidden on the site is left out, so search
-- never matches or quotes text visitors cannot see. Bodies saved before this
-- migration hold no sections and keep the same text, so the stored search
-- vectors need no rewrite.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_plain_text(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT coalesce(string_agg(t.text #>> '{}', ' ' ORDER BY b.n, p.n, t.n), '')
    FROM jsonb_path_query(body, 'lax $[*]') WITH ORDINALITY AS b(block, n)
    CROSS JOIN LATERAL unnest(ARRAY[
        '$.children[*].text',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).heading',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).subheading',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).text',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).quote',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).name',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).role',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).cards[*].title',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).cards[*].text',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).items[*].question',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).items[*].answer[*].children[*].text',
        '$ ? (@._type starts with "section" && !(@.settings.hidden == true)).columns[*].blocks[*].children[*].text'
    ]::jsonpath[]) WITH ORDINALITY AS p(path, n)
    CROSS JOIN LATERAL jsonb_path_query(b.block, p.path) WITH ORDINALITY AS t(text, n)
    WHERE jsonb_typeof(t.text) = 'string'
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_plain_text(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT coalesce(string_agg(span #>> '{}', ' '), '')
    FROM jsonb_path_query(body, 'lax $[*].children[*].text ? (@.type() == "string")') AS span
$$;
-- +goose StatementEnd

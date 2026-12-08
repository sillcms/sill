-- +goose Up
-- The one mapping from language code to text-search configuration. Languages
-- PostgreSQL has no stemmer for (Hebrew, Japanese, ...) fall back to simple,
-- which lowercases words without stemming or stop words. Changing a mapping
-- leaves stored vectors stale until the rows are rewritten.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_search_config(lang text) RETURNS regconfig
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT (CASE split_part(lower(lang), '-', 1)
        WHEN 'ar' THEN 'arabic'
        WHEN 'ca' THEN 'catalan'
        WHEN 'da' THEN 'danish'
        WHEN 'de' THEN 'german'
        WHEN 'el' THEN 'greek'
        WHEN 'en' THEN 'english'
        WHEN 'es' THEN 'spanish'
        WHEN 'eu' THEN 'basque'
        WHEN 'fi' THEN 'finnish'
        WHEN 'fr' THEN 'french'
        WHEN 'ga' THEN 'irish'
        WHEN 'hi' THEN 'hindi'
        WHEN 'hu' THEN 'hungarian'
        WHEN 'hy' THEN 'armenian'
        WHEN 'id' THEN 'indonesian'
        WHEN 'it' THEN 'italian'
        WHEN 'lt' THEN 'lithuanian'
        WHEN 'nb' THEN 'norwegian'
        WHEN 'ne' THEN 'nepali'
        WHEN 'nl' THEN 'dutch'
        WHEN 'nn' THEN 'norwegian'
        WHEN 'no' THEN 'norwegian'
        WHEN 'pt' THEN 'portuguese'
        WHEN 'ro' THEN 'romanian'
        WHEN 'ru' THEN 'russian'
        WHEN 'sr' THEN 'serbian'
        WHEN 'sv' THEN 'swedish'
        WHEN 'ta' THEN 'tamil'
        WHEN 'tr' THEN 'turkish'
        WHEN 'yi' THEN 'yiddish'
        ELSE 'simple'
    END)::regconfig
$$;
-- +goose StatementEnd

-- Plain text of a Portable Text body: the text of every span, in order.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_plain_text(body jsonb) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT coalesce(string_agg(span #>> '{}', ' '), '')
    FROM jsonb_path_query(body, 'lax $[*].children[*].text ? (@.type() == "string")') AS span
$$;
-- +goose StatementEnd

ALTER TABLE entries ADD COLUMN IF NOT EXISTS search tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector(entry_search_config(lang), title), 'A') ||
    setweight(to_tsvector(entry_search_config(lang), entry_plain_text(body)), 'B')
) STORED;

CREATE INDEX IF NOT EXISTS entries_search ON entries USING gin (search) WHERE status = 'published';

-- +goose Down
DROP INDEX IF EXISTS entries_search;
ALTER TABLE entries DROP COLUMN IF EXISTS search;
DROP FUNCTION IF EXISTS entry_plain_text(jsonb);
DROP FUNCTION IF EXISTS entry_search_config(text);

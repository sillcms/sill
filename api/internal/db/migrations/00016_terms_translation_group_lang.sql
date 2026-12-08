-- +goose Up
-- A group holds one taxonomy: terms of another taxonomy than the group's oldest
-- term move out, one new group per taxonomy so they stay translations of each other.
WITH firsts AS (
    SELECT DISTINCT ON (translation_group) translation_group, taxonomy
    FROM terms ORDER BY translation_group, created_at, id
), moves AS (
    SELECT t.translation_group, t.taxonomy, gen_random_uuid() AS new_group
    FROM terms t JOIN firsts f USING (translation_group)
    WHERE t.taxonomy <> f.taxonomy
    GROUP BY t.translation_group, t.taxonomy
)
UPDATE terms SET translation_group = moves.new_group
FROM moves
WHERE terms.translation_group = moves.translation_group AND terms.taxonomy = moves.taxonomy;
-- Terms created before this index could share a language within a group; the
-- later ones move to their own group so the index can be built.
UPDATE terms SET translation_group = gen_random_uuid()
WHERE id IN (
    SELECT id FROM (
        SELECT id, row_number() OVER (PARTITION BY translation_group, lang ORDER BY created_at, id) AS n
        FROM terms
    ) ranked
    WHERE n > 1
);
CREATE UNIQUE INDEX IF NOT EXISTS terms_translation_group_lang ON terms (translation_group, lang);

-- +goose Down
DROP INDEX IF EXISTS terms_translation_group_lang;

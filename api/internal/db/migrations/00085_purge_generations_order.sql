-- +goose Up
-- Pruning keeps the newest purge generations in (generation, tag) order and
-- deletes the rest in batches; this index lets each batch read only the rows
-- it keeps and deletes instead of scanning the whole table.
CREATE INDEX IF NOT EXISTS purge_generations_generation_tag_idx
    ON purge_generations (generation, tag);

-- +goose Down
DROP INDEX IF EXISTS purge_generations_generation_tag_idx;

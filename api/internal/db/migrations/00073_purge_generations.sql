-- +goose Up
-- Purge generations are the durable source of truth for shared-cache
-- invalidation; pending_publish_tags can be drained while these stay behind.
-- The singleton counter row serializes allocation until commit, so generation
-- order is also commit order. It starts at 1 because zero marks a purge
-- outside the durable sequence.
CREATE TABLE IF NOT EXISTS purge_generation_state (
    id         boolean PRIMARY KEY CHECK (id),
    generation bigint NOT NULL
);
INSERT INTO purge_generation_state (id, generation) VALUES (true, 1)
ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS purge_generations (
    tag        text PRIMARY KEY,
    generation bigint NOT NULL CHECK (generation > 0)
);

-- +goose Down
DROP TABLE IF EXISTS purge_generations;
DROP TABLE IF EXISTS purge_generation_state;

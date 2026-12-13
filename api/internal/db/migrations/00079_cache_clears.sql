-- +goose Up
-- One row recording the latest manual cache clear from Settings > Cache.
-- Locking this row serializes concurrent presses and enforces the cooldown
-- across API instances.
CREATE TABLE IF NOT EXISTS cache_clear_state (
    id         boolean PRIMARY KEY DEFAULT true CHECK (id),
    cleared_at timestamptz,
    cleared_by uuid REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS cache_clear_state_cleared_by_idx ON cache_clear_state (cleared_by);
INSERT INTO cache_clear_state (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS cache_clear_state;

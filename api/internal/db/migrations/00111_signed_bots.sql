-- +goose Up
-- signed_bots: one row per verified Web Bot Auth key id seen on the public
-- site. Only the key id, the declared key directory host and counters are
-- kept, never an address or header. Rows not seen for 30 days are pruned.
CREATE TABLE IF NOT EXISTS signed_bots (
    key_id         text PRIMARY KEY,
    agent          text NOT NULL,
    first_seen     timestamptz NOT NULL,
    last_seen      timestamptz NOT NULL,
    hits           bigint NOT NULL CHECK (hits > 0),
    last_treatment text NOT NULL CHECK (last_treatment IN ('served', 'rate_limited', 'refused'))
);
CREATE INDEX IF NOT EXISTS signed_bots_last_seen_idx ON signed_bots (last_seen);

-- +goose Down
DROP TABLE IF EXISTS signed_bots;

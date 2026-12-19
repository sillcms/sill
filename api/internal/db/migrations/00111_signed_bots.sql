-- +goose Up
-- signed_bots: one row per verified Web Bot Auth key id and key directory host
-- seen on the public site. Only the key id, the declared key directory host and
-- counters are kept, never an address or header. Rows not seen for 30 days are
-- pruned, and the table keeps at most 10000 rows (the oldest last_seen goes first).
CREATE TABLE IF NOT EXISTS signed_bots (
    agent          text NOT NULL,
    key_id         text NOT NULL,
    first_seen     timestamptz NOT NULL,
    last_seen      timestamptz NOT NULL,
    hits           bigint NOT NULL CHECK (hits > 0),
    last_treatment text NOT NULL CHECK (last_treatment IN ('served', 'rate_limited', 'refused', 'error')),
    PRIMARY KEY (agent, key_id)
);
CREATE INDEX IF NOT EXISTS signed_bots_last_seen_idx ON signed_bots (last_seen);

-- signed_bot_flushes: ids of the batches already added to signed_bots, so a
-- batch retried after an unclear write is counted once. Pruned after a day.
CREATE TABLE IF NOT EXISTS signed_bot_flushes (
    batch_id uuid PRIMARY KEY,
    at       timestamptz NOT NULL DEFAULT now()
);

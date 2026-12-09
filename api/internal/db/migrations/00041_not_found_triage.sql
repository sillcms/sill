-- +goose Up
-- bot stays true only while every hit came from a crawler; seen_at is set when an editor marks the log read.
ALTER TABLE not_found_log ADD COLUMN IF NOT EXISTS referrer text CHECK (char_length(referrer) <= 500);
ALTER TABLE not_found_log ADD COLUMN IF NOT EXISTS bot boolean NOT NULL DEFAULT false;
ALTER TABLE not_found_log ADD COLUMN IF NOT EXISTS ignored_at timestamptz;
ALTER TABLE not_found_log ADD COLUMN IF NOT EXISTS seen_at timestamptz;

-- One row per path and UTC day keeps "hits in the last 30 days" bounded by the log's row cap.
CREATE TABLE IF NOT EXISTS not_found_events (
    path text NOT NULL REFERENCES not_found_log (path) ON DELETE CASCADE,
    day  date NOT NULL,
    hits bigint NOT NULL DEFAULT 0 CHECK (hits >= 0),
    PRIMARY KEY (path, day)
);

-- +goose Down
DROP TABLE IF EXISTS not_found_events;
ALTER TABLE not_found_log DROP COLUMN IF EXISTS seen_at;
ALTER TABLE not_found_log DROP COLUMN IF EXISTS ignored_at;
ALTER TABLE not_found_log DROP COLUMN IF EXISTS bot;
ALTER TABLE not_found_log DROP COLUMN IF EXISTS referrer;

-- +goose Up
-- The content model the site is published under: one row. The servers that run
-- it confirm it every minute (seen_at); when they stop, a server with another
-- model takes the row over. pending says that the whole site still has to be
-- published under it.
CREATE TABLE IF NOT EXISTS published_content_model (
    id      boolean PRIMARY KEY DEFAULT true CHECK (id),
    hash    text NOT NULL,
    pending boolean NOT NULL,
    seen_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS published_content_model;

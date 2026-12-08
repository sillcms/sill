-- +goose Up
CREATE TABLE IF NOT EXISTS webhook_endpoints (
    id               uuid PRIMARY KEY,
    url              text NOT NULL,
    events           text[] NOT NULL,
    secret           text NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    last_status      integer,
    last_error       text NOT NULL DEFAULT '',
    last_delivery_at timestamptz
);

-- +goose Down
DROP TABLE IF EXISTS webhook_endpoints;

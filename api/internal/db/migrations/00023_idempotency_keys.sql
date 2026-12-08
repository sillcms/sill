-- +goose Up
-- Responses to admin create requests are replayed for one day when the client
-- retries with the same Idempotency-Key and body.
CREATE TABLE IF NOT EXISTS idempotency_keys (
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    method        text NOT NULL,
    path          text NOT NULL,
    key           text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 255),
    body_hash     bytea NOT NULL,
    status        integer,
    content_type  text NOT NULL DEFAULT '',
    response_body bytea,
    replayable    boolean NOT NULL DEFAULT true,
    lease_token   uuid NOT NULL,
    locked_until  timestamptz NOT NULL DEFAULT now() + interval '5 minutes',
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL DEFAULT now() + interval '24 hours',
    PRIMARY KEY (user_id, method, path, key)
);
CREATE INDEX IF NOT EXISTS idempotency_keys_expires_at ON idempotency_keys (expires_at);

-- +goose Down
DROP TABLE IF EXISTS idempotency_keys;

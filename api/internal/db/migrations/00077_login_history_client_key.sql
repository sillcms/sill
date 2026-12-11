-- +goose Up
-- The client a login attempt came from, as the rate limiter keys it: the
-- address for IPv4 and its /64 for IPv6. The password lockout counts failures
-- per email and client key, so rotating addresses inside one IPv6 /64 does not
-- reset it. Rows written before this migration have an empty key.
ALTER TABLE login_history ADD COLUMN IF NOT EXISTS client_key text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE login_history DROP COLUMN IF EXISTS client_key;

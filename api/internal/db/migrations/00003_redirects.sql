-- +goose Up
CREATE TABLE redirects (
    id          uuid PRIMARY KEY,
    source_path text NOT NULL UNIQUE CHECK (left(source_path, 1) = '/'),
    target      text NOT NULL CHECK (
        left(target, 1) = '/' OR target ~* '^https?://[^[:space:]/]+'
    ),
    status      integer NOT NULL CHECK (status IN (301, 302, 307, 410, 451)),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE not_found_log (
    path       text PRIMARY KEY CHECK (left(path, 1) = '/' AND char_length(path) <= 500),
    hits       bigint NOT NULL DEFAULT 0 CHECK (hits >= 0),
    first_seen timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE not_found_log;
DROP TABLE redirects;

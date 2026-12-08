-- +goose Up
CREATE TABLE IF NOT EXISTS password_policy (
    id           boolean PRIMARY KEY DEFAULT true CHECK (id),
    min_length   integer NOT NULL DEFAULT 12 CHECK (min_length BETWEEN 8 AND 128),
    breach_check boolean NOT NULL DEFAULT false,
    updated_at   timestamptz NOT NULL DEFAULT now()
);
INSERT INTO password_policy (id) VALUES (true) ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS password_policy;

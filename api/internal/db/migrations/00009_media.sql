-- +goose Up
CREATE TABLE media (
    id uuid PRIMARY KEY,
    storage_key text NOT NULL UNIQUE,
    filename text NOT NULL,
    mime text NOT NULL,
    size bigint NOT NULL,
    width int,
    height int,
    alt text NOT NULL DEFAULT '',
    sha256 text NOT NULL,
    uploaded_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX media_created_at_idx ON media (created_at DESC);

-- +goose Down
DROP TABLE media;

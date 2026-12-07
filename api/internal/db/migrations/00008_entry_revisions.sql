-- +goose Up
CREATE TABLE entry_revisions (
    id uuid PRIMARY KEY,
    entry_id uuid NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    title text NOT NULL,
    slug text NOT NULL,
    status text NOT NULL,
    body jsonb NOT NULL,
    seo jsonb NOT NULL,
    author_id uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX entry_revisions_entry_created_idx
    ON entry_revisions (entry_id, created_at DESC);

-- +goose Down
DROP TABLE entry_revisions;

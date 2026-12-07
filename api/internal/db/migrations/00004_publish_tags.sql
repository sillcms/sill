-- +goose Up
CREATE TABLE pending_publish_tags (
    tag        text PRIMARY KEY,
    changed_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE pending_publish_tags;

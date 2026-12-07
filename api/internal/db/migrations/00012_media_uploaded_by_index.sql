-- +goose Up
CREATE INDEX IF NOT EXISTS media_uploaded_by_idx ON media (uploaded_by);

-- +goose Down
DROP INDEX IF EXISTS media_uploaded_by_idx;

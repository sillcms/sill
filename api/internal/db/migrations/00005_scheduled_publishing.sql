-- +goose Up
ALTER TABLE entries ADD COLUMN publish_at timestamptz;
CREATE INDEX entries_scheduled_publish_at ON entries (publish_at) WHERE status = 'scheduled';
ALTER TABLE entries ADD CONSTRAINT entries_scheduled_publish_at_required
    CHECK (status <> 'scheduled' OR publish_at IS NOT NULL);

-- +goose Down
ALTER TABLE entries DROP CONSTRAINT entries_scheduled_publish_at_required;
DROP INDEX entries_scheduled_publish_at;
ALTER TABLE entries DROP COLUMN publish_at;

-- +goose Up
ALTER TABLE media ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT 'live';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'media_status_check') THEN
        ALTER TABLE media ADD CONSTRAINT media_status_check CHECK (status IN ('pending', 'live'));
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX IF NOT EXISTS media_pending_created_at_idx ON media (created_at) WHERE status = 'pending';

-- +goose Down
DROP INDEX IF EXISTS media_pending_created_at_idx;
ALTER TABLE media DROP CONSTRAINT IF EXISTS media_status_check;
ALTER TABLE media DROP COLUMN IF EXISTS status;

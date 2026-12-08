-- +goose Up
ALTER TABLE entries
    ADD COLUMN IF NOT EXISTS translation_status text NOT NULL DEFAULT 'in_progress',
    ADD COLUMN IF NOT EXISTS source_changed boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'entries_translation_status_check' AND conrelid = 'entries'::regclass) THEN
        ALTER TABLE entries ADD CONSTRAINT entries_translation_status_check
            CHECK (translation_status IN ('in_progress', 'needs_review', 'done'));
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_translation_status_check;
ALTER TABLE entries DROP COLUMN IF EXISTS source_changed;
ALTER TABLE entries DROP COLUMN IF EXISTS translation_status;

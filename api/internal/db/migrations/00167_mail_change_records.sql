-- +goose Up
-- Who last saved the sender settings or the text of one mail. A restored text
-- keeps its row with edited false, so the restore itself has a time and an author
-- while the built-in text is in use again.
ALTER TABLE email_settings ADD COLUMN IF NOT EXISTS updated_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS email_settings_updated_by ON email_settings (updated_by);

ALTER TABLE email_texts ADD COLUMN IF NOT EXISTS edited boolean NOT NULL DEFAULT true;
ALTER TABLE email_texts ADD COLUMN IF NOT EXISTS updated_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS email_texts_updated_by ON email_texts (updated_by);

-- +goose Down
DROP INDEX IF EXISTS email_texts_updated_by;
ALTER TABLE email_texts DROP COLUMN IF EXISTS updated_by;
ALTER TABLE email_texts DROP COLUMN IF EXISTS edited;
DROP INDEX IF EXISTS email_settings_updated_by;
ALTER TABLE email_settings DROP COLUMN IF EXISTS updated_by;

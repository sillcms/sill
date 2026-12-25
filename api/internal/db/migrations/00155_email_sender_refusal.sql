-- +goose Up
-- When the mail server last refused sender_address for a mail, and its SMTP reply
-- code. Both are null once it takes a mail from that address, or when another
-- address is saved.
ALTER TABLE email_settings
    ADD COLUMN IF NOT EXISTS sender_refused_at timestamptz,
    ADD COLUMN IF NOT EXISTS sender_refused_code integer;

-- +goose Down
ALTER TABLE email_settings
    DROP COLUMN IF EXISTS sender_refused_at,
    DROP COLUMN IF EXISTS sender_refused_code;

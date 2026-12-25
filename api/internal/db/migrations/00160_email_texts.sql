-- +goose Up
-- The mail texts that an administrator edited, by the mail's key in the mailtexts
-- package. A mail without a row goes out with its built-in text.
CREATE TABLE IF NOT EXISTS email_texts (
    key        text PRIMARY KEY,
    subject    text NOT NULL,
    text       text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT email_texts_subject_check CHECK (subject !~ '[\r\n]')
);

-- What a queued notification mail needs to go out with the text of the moment it
-- is sent. subject and body hold the built-in text. A mail queued before this
-- migration has no key and goes out as it was written.
ALTER TABLE email_outbox
    ADD COLUMN IF NOT EXISTS mail_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS mail_values jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE email_outbox
    DROP COLUMN IF EXISTS mail_values,
    DROP COLUMN IF EXISTS mail_key;
DROP TABLE IF EXISTS email_texts;

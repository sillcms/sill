-- +goose Up
-- One row, apart from site_settings: nothing here reaches a public page, so a
-- save must not purge the site. An empty sender_name or sender_address means the
-- one in MAIL_FROM. events_off holds only the notification events that send no
-- mail, so a new event starts on.
CREATE TABLE IF NOT EXISTS email_settings (
    id             boolean PRIMARY KEY DEFAULT true CHECK (id),
    sender_name    text NOT NULL DEFAULT '',
    sender_address text NOT NULL DEFAULT '',
    reply_to       text NOT NULL DEFAULT '',
    dkim_selector  text NOT NULL DEFAULT '',
    events_off     text[] NOT NULL DEFAULT '{}',
    domain_check   jsonb,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT email_settings_headers_check CHECK ((sender_name || sender_address || reply_to) !~ '[\r\n]')
);

-- +goose Down
DROP TABLE IF EXISTS email_settings;

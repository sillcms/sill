-- +goose Up
-- The mails that Sill sent in the last weeks, so that a provider's report about
-- a mail that came back can be matched to one of them. message_id is the
-- Message-ID header without its angle brackets. Nothing of a mail's text is kept.
CREATE TABLE IF NOT EXISTS sent_mails (
    message_id text PRIMARY KEY,
    mail_key   text NOT NULL,
    to_address text NOT NULL,
    sent_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS sent_mails_recipient_idx ON sent_mails (lower(to_address), sent_at DESC);

-- What a provider reported about a mail: it came back for good, or its recipient
-- marked it as spam. id is the provider with its own id of the report. Each mail
-- has at most one report of a kind, however often a provider sends it. by_recipient
-- is true when the report named no mail and got the latest one to its recipient. The id
-- outlives the mail, so that an old report sent again is still known. The cleanup
-- then empties the rest, so kind and received_at can be NULL.
CREATE TABLE IF NOT EXISTS mail_reports (
    id          text PRIMARY KEY,
    message_id  text REFERENCES sent_mails (message_id) ON DELETE SET NULL,
    kind        text CHECK (kind IN ('returned', 'spam')),
    reason      text NOT NULL,
    received_at timestamptz DEFAULT now(),
    by_recipient boolean NOT NULL DEFAULT false,
    UNIQUE (message_id, kind)
);

-- The addresses that get no notification mail. A mark belongs to the address and
-- not to a person: an invited address can have one before it has an account.
CREATE TABLE IF NOT EXISTS marked_addresses (
    id        uuid PRIMARY KEY,
    address   text NOT NULL UNIQUE CHECK (address = lower(address)),
    kind      text NOT NULL CHECK (kind IN ('returned', 'spam')),
    reason    text NOT NULL,
    marked_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS marked_addresses;
DROP TABLE IF EXISTS mail_reports;
DROP TABLE IF EXISTS sent_mails;

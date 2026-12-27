-- +goose Up
-- The last daily mail about agents' drafts of each person who gets it. A new day
-- replaces the row, and a mail goes out only for the day the row has, from
-- 'queued' to 'sending' once, so nobody gets two mails for one day. A row that
-- stays 'sending' is a mail that may have gone out. covered_until is up to when
-- the last mail that did go out listed drafts.
CREATE TABLE IF NOT EXISTS draft_digests (
    user_id       uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    day           date NOT NULL,
    status        text NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'sending', 'sent', 'skipped', 'failed')),
    covered_until timestamptz
);

-- The last day, in the site's time zone, whose mails were queued.
ALTER TABLE email_settings ADD COLUMN IF NOT EXISTS digest_day date;

-- +goose Down
ALTER TABLE email_settings DROP COLUMN IF EXISTS digest_day;
DROP TABLE IF EXISTS draft_digests;

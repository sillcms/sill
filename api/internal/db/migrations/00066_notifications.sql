-- +goose Up
-- dedupe_key lets a producer that runs repeatedly, such as the daily token
-- expiry sweep, notify about the same thing once; NULL never conflicts.
CREATE TABLE IF NOT EXISTS notifications (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    event      text NOT NULL,
    title      text NOT NULL,
    body       text NOT NULL DEFAULT '',
    link       text NOT NULL DEFAULT '',
    dedupe_key text,
    read_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, dedupe_key)
);

CREATE INDEX IF NOT EXISTS notifications_user_created_idx ON notifications (user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS notifications_user_unread_idx ON notifications (user_id) WHERE read_at IS NULL;

-- email_events holds only the events a user turned off, so a new event
-- starts on. Quiet hours are minutes after local midnight in time_zone.
CREATE TABLE IF NOT EXISTS notification_preferences (
    user_id       uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    email_enabled boolean NOT NULL DEFAULT true,
    email_events  jsonb NOT NULL DEFAULT '{}',
    quiet_start   smallint CHECK (quiet_start BETWEEN 0 AND 1439),
    quiet_end     smallint CHECK (quiet_end BETWEEN 0 AND 1439),
    time_zone     text NOT NULL DEFAULT 'UTC',
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK ((quiet_start IS NULL) = (quiet_end IS NULL))
);

CREATE TABLE IF NOT EXISTS email_outbox (
    id              uuid PRIMARY KEY,
    user_id         uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    notification_id uuid REFERENCES notifications (id) ON DELETE SET NULL,
    to_address      text NOT NULL,
    subject         text NOT NULL,
    body            text NOT NULL,
    status          text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'failed', 'cancelled')),
    attempts        integer NOT NULL DEFAULT 0,
    last_error      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz
);

CREATE INDEX IF NOT EXISTS email_outbox_user_id_idx ON email_outbox (user_id);
CREATE INDEX IF NOT EXISTS email_outbox_notification_id_idx ON email_outbox (notification_id);

-- +goose Down
DROP TABLE IF EXISTS email_outbox;
DROP TABLE IF EXISTS notification_preferences;
DROP TABLE IF EXISTS notifications;

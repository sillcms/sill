-- +goose Up
-- Catch-up producers for the same deduped notification can overlap, so one
-- outbox row per notification is enforced here rather than by a lookup.
-- Detach duplicates first: a database that ran overlapping producers cannot
-- otherwise gain the index. A duplicate still waiting to send is cancelled.
WITH ranked AS (
    SELECT id,
        row_number() OVER (
            PARTITION BY notification_id
            ORDER BY CASE status WHEN 'sent' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END, created_at, id
        ) AS rn
    FROM email_outbox
    WHERE notification_id IS NOT NULL
)
UPDATE email_outbox o
SET notification_id = NULL,
    status = CASE WHEN o.status = 'queued' THEN 'cancelled' ELSE o.status END,
    last_error = CASE WHEN o.status = 'queued' THEN 'duplicate notification email' ELSE o.last_error END
FROM ranked
WHERE o.id = ranked.id AND ranked.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS email_outbox_notification_once_idx ON email_outbox (notification_id);
DROP INDEX IF EXISTS email_outbox_notification_id_idx;

-- +goose Down
CREATE INDEX IF NOT EXISTS email_outbox_notification_id_idx ON email_outbox (notification_id);
DROP INDEX IF EXISTS email_outbox_notification_once_idx;

-- +goose Up
-- Zero turns lockout and the scheduled change off; session length stays in session_policy.
ALTER TABLE password_policy ADD COLUMN IF NOT EXISTS block_site_name boolean NOT NULL DEFAULT false;
ALTER TABLE password_policy ADD COLUMN IF NOT EXISTS lockout_attempts integer NOT NULL DEFAULT 0
    CHECK (lockout_attempts = 0 OR lockout_attempts BETWEEN 3 AND 100);
ALTER TABLE password_policy ADD COLUMN IF NOT EXISTS lockout_minutes integer NOT NULL DEFAULT 15
    CHECK (lockout_minutes BETWEEN 0 AND 1440);
ALTER TABLE password_policy ADD COLUMN IF NOT EXISTS change_every_days integer NOT NULL DEFAULT 0
    CHECK (change_every_days BETWEEN 0 AND 3650);
-- A zero-minute window would count no failures, so lockout on needs a real window.
ALTER TABLE password_policy DROP CONSTRAINT IF EXISTS password_policy_lockout_window;
ALTER TABLE password_policy ADD CONSTRAINT password_policy_lockout_window
    CHECK (lockout_attempts = 0 OR lockout_minutes BETWEEN 1 AND 1440);

-- +goose Down
ALTER TABLE password_policy DROP CONSTRAINT IF EXISTS password_policy_lockout_window;
ALTER TABLE password_policy DROP COLUMN IF EXISTS change_every_days;
ALTER TABLE password_policy DROP COLUMN IF EXISTS lockout_minutes;
ALTER TABLE password_policy DROP COLUMN IF EXISTS lockout_attempts;
ALTER TABLE password_policy DROP COLUMN IF EXISTS block_site_name;

-- +goose Up
-- grace_days is how long someone may sign in without a second step after their
-- role began to need one. required_since holds, for each role in required_roles,
-- when it was put there. A role required from before this column gets the last
-- save, the latest time it can have been.
ALTER TABLE two_factor_policy
    ADD COLUMN IF NOT EXISTS grace_days integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS required_since jsonb NOT NULL DEFAULT '{}';
ALTER TABLE two_factor_policy DROP CONSTRAINT IF EXISTS two_factor_policy_grace_days_check;
ALTER TABLE two_factor_policy ADD CONSTRAINT two_factor_policy_grace_days_check CHECK (grace_days BETWEEN 0 AND 90);
UPDATE two_factor_policy SET required_since = (SELECT jsonb_object_agg(r, updated_at) FROM unnest(required_roles) AS r)
    WHERE required_since = '{}' AND required_roles <> '{}';

-- role_since is when the user got the role they have now. No earlier change of
-- role was recorded, so an existing account counts from when it was made.
-- two_factor_reminded_at is when an administrator last had a reminder to set up
-- two-step verification sent to them.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS role_since timestamptz,
    ADD COLUMN IF NOT EXISTS two_factor_reminded_at timestamptz;
UPDATE users SET role_since = created_at WHERE role_since IS NULL;
ALTER TABLE users
    ALTER COLUMN role_since SET DEFAULT now(),
    ALTER COLUMN role_since SET NOT NULL;

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS two_factor_reminded_at,
    DROP COLUMN IF EXISTS role_since;
ALTER TABLE two_factor_policy
    DROP COLUMN IF EXISTS required_since,
    DROP COLUMN IF EXISTS grace_days;

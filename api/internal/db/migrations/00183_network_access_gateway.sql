-- +goose Up
ALTER TABLE network_access ADD COLUMN IF NOT EXISTS gateway jsonb NOT NULL DEFAULT '{"mode":"off"}'::jsonb;

ALTER TABLE network_access_attempts ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT 'network';
ALTER TABLE network_access_attempts DROP CONSTRAINT IF EXISTS network_access_attempts_pkey;
ALTER TABLE network_access_attempts ADD PRIMARY KEY (address, kind, subject, day, reason);
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'network_access_attempts_reason_check') THEN
        ALTER TABLE network_access_attempts ADD CONSTRAINT network_access_attempts_reason_check CHECK (reason IN ('network', 'gateway'));
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE network_access_attempts DROP CONSTRAINT IF EXISTS network_access_attempts_reason_check;
ALTER TABLE network_access_attempts DROP CONSTRAINT IF EXISTS network_access_attempts_pkey;
ALTER TABLE network_access_attempts DROP COLUMN IF EXISTS reason;
ALTER TABLE network_access_attempts ADD PRIMARY KEY (address, kind, subject, day);
ALTER TABLE network_access DROP COLUMN IF EXISTS gateway;

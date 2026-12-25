-- +goose Up
-- resent marks an entry event that someone sent again. Its job said so before,
-- and River deletes a finished job after a day.
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS resent boolean NOT NULL DEFAULT false;

-- River's tables are made after these migrations, so a new database has none yet
-- and no delivery to mark.
-- +goose StatementBegin
DO $$
BEGIN
    IF to_regclass('river_job') IS NOT NULL THEN
        UPDATE webhook_deliveries d SET resent = true FROM river_job j
        WHERE j.kind = 'webhook_delivery' AND j.args @> '{"resent": true}' AND (j.args->>'delivery_id')::bigint = d.id;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS resent;

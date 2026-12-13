-- +goose Up
-- trashed_at records when an entry went into the trash; the trash purge job
-- deletes entries trashed more than 30 days ago. A trigger keeps it in step
-- with status on every write path and sets it itself: a row inserted into the
-- trash, or moved there, gets now() whatever value the write supplied, and a
-- row that stays in the trash may move it later but never earlier, so no
-- import or copy of entry columns can back-date it into an immediate purge.
-- Entries already in the trash start their 30 days now, so the first purge
-- run deletes none of them.
ALTER TABLE entries ADD COLUMN IF NOT EXISTS trashed_at timestamptz;
UPDATE entries SET trashed_at = now() WHERE status = 'trash' AND trashed_at IS NULL;
CREATE INDEX IF NOT EXISTS entries_trashed_at ON entries (trashed_at) WHERE trashed_at IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entries_trashed_at_sync() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status <> 'trash' THEN
        NEW.trashed_at := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.status <> 'trash' OR OLD.trashed_at IS NULL THEN
        NEW.trashed_at := now();
    ELSE
        NEW.trashed_at := least(greatest(OLD.trashed_at, NEW.trashed_at), now());
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS entries_trashed_at_sync ON entries;
CREATE TRIGGER entries_trashed_at_sync BEFORE INSERT OR UPDATE OF status, trashed_at ON entries
    FOR EACH ROW EXECUTE FUNCTION entries_trashed_at_sync();

-- pg_restore loads entries before it creates the trigger, so restored trash
-- keeps the backup's trashed_at. A restore writes this row before it starts
-- and deletes it in the transaction that gives the trash a fresh 30 days.
-- While the row exists the purge does that reset itself before it deletes
-- anything. Backups leave this table out, so a restore never drops it.
CREATE TABLE IF NOT EXISTS trash_restore_marker (
    one boolean PRIMARY KEY DEFAULT true CHECK (one),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS trash_restore_marker;
DROP TRIGGER IF EXISTS entries_trashed_at_sync ON entries;
DROP FUNCTION IF EXISTS entries_trashed_at_sync();
DROP INDEX IF EXISTS entries_trashed_at;
ALTER TABLE entries DROP COLUMN IF EXISTS trashed_at;

-- pg_temp.publishing_off() switches the stored publishing connection off until an
-- administrator turns it on for the server that now runs on this database: a
-- copied database must not publish over the live site or send its records to the live monitoring service. The new version refuses a
-- write made against any version shown before the restore. A restore from the
-- admin and scripts/restore.sh both call it; a dump from an older version has no
-- such table.
CREATE FUNCTION pg_temp.publishing_off() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
	IF to_regclass('host_connections') IS NOT NULL THEN
		UPDATE host_connections SET restored = true, enabled = false, auto_publish = false, version = gen_random_uuid();
	END IF;
	IF to_regclass('monitoring_connections') IS NOT NULL THEN
		UPDATE monitoring_connections SET restored = true, enabled = false, version = gen_random_uuid();
	END IF;
END $$;

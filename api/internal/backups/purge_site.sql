-- Clears every page of a shared page cache once a server starts on a database
-- that went back in time. The cache ignores a purge at a generation it has
-- already seen, and this database does not know which those are. The clock in
-- milliseconds is past every counter that goes up by one for each purge.
DO $$
BEGIN
	IF to_regclass('purge_generations') IS NOT NULL THEN
		WITH tick AS (UPDATE purge_generation_state
			SET generation = greatest(generation + 1, (extract(epoch FROM now()) * 1000)::bigint) RETURNING generation)
		INSERT INTO purge_generations (tag, generation) SELECT 'site', generation FROM tick
			ON CONFLICT (tag) DO UPDATE SET generation = excluded.generation;
	END IF;
END $$;

-- +goose Up
-- The database source snapshots a WordPress MySQL database into the same
-- stored artifact shape a scan consumes, so one run row can name either
-- origin.
ALTER TABLE wordpress_import_runs DROP CONSTRAINT IF EXISTS wordpress_import_runs_source_check;
ALTER TABLE wordpress_import_runs ADD CONSTRAINT wordpress_import_runs_source_check
    CHECK (source IN ('wxr', 'database'));

-- +goose Down
ALTER TABLE wordpress_import_runs DROP CONSTRAINT IF EXISTS wordpress_import_runs_source_check;
ALTER TABLE wordpress_import_runs ADD CONSTRAINT wordpress_import_runs_source_check
    CHECK (source IN ('wxr'));

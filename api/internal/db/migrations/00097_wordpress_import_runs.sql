-- +goose Up
-- An import run keeps the scan it was started from. The partial unique index
-- makes starting the same scan twice return the one import run instead of
-- writing a second copy of its objects.
ALTER TABLE wordpress_import_runs ADD COLUMN IF NOT EXISTS scan_run_id uuid REFERENCES wordpress_import_runs (id) ON DELETE SET NULL;
ALTER TABLE wordpress_import_runs DROP CONSTRAINT IF EXISTS wordpress_import_runs_scan_run_not_self;
ALTER TABLE wordpress_import_runs ADD CONSTRAINT wordpress_import_runs_scan_run_not_self
    CHECK (scan_run_id IS NULL OR scan_run_id <> id);
CREATE UNIQUE INDEX IF NOT EXISTS wordpress_import_runs_scan_run_import
    ON wordpress_import_runs (scan_run_id) WHERE scan_run_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS wordpress_import_runs_scan_run_import;
ALTER TABLE wordpress_import_runs DROP CONSTRAINT IF EXISTS wordpress_import_runs_scan_run_not_self;
ALTER TABLE wordpress_import_runs DROP COLUMN IF EXISTS scan_run_id;

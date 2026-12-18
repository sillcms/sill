-- +goose Up
ALTER TABLE wordpress_import_map DROP CONSTRAINT IF EXISTS wordpress_import_map_kind_check;
ALTER TABLE wordpress_import_map ADD CONSTRAINT wordpress_import_map_kind_check
    CHECK (kind IN ('post', 'page', 'custom_post', 'media', 'menu', 'menu_item', 'term', 'author', 'comment', 'redirect'));

ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS source_path text NOT NULL DEFAULT '';
ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS destination_path text NOT NULL DEFAULT '';
ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS permalink_outcome text NOT NULL DEFAULT '';
ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS permalink_reason text NOT NULL DEFAULT '';
ALTER TABLE wordpress_import_map ADD COLUMN IF NOT EXISTS permalink_scan_run_id uuid REFERENCES wordpress_import_runs (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS wordpress_import_map_permalink_scan_run_idx ON wordpress_import_map (permalink_scan_run_id);
ALTER TABLE wordpress_import_map DROP CONSTRAINT IF EXISTS wordpress_import_map_permalink_outcome_check;
ALTER TABLE wordpress_import_map ADD CONSTRAINT wordpress_import_map_permalink_outcome_check
    CHECK (permalink_outcome IN ('', 'kept', 'redirect', 'unavailable'));

ALTER TABLE redirects ADD COLUMN IF NOT EXISTS only_when_missing boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE redirects DROP COLUMN IF EXISTS only_when_missing;
ALTER TABLE wordpress_import_map DROP CONSTRAINT IF EXISTS wordpress_import_map_permalink_outcome_check;
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS permalink_outcome;
DROP INDEX IF EXISTS wordpress_import_map_permalink_scan_run_idx;
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS permalink_scan_run_id;
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS permalink_reason;
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS destination_path;
ALTER TABLE wordpress_import_map DROP COLUMN IF EXISTS source_path;
ALTER TABLE wordpress_import_map DROP CONSTRAINT IF EXISTS wordpress_import_map_kind_check;
ALTER TABLE wordpress_import_map ADD CONSTRAINT wordpress_import_map_kind_check
    CHECK (kind IN ('post', 'page', 'custom_post', 'media', 'menu', 'menu_item', 'term', 'author', 'comment'));

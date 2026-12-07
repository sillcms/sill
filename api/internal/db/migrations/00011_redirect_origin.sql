-- +goose Up
-- entry_id marks redirects an entry move created; NULL means an editor manages the row.
ALTER TABLE redirects ADD COLUMN IF NOT EXISTS entry_id uuid REFERENCES entries (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS redirects_entry_id_idx ON redirects (entry_id);

-- +goose Down
DROP INDEX IF EXISTS redirects_entry_id_idx;
ALTER TABLE redirects DROP COLUMN IF EXISTS entry_id;

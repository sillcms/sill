-- +goose Up
-- term_id marks redirects a term slug change or merge created; NULL means something else manages the row.
ALTER TABLE redirects ADD COLUMN IF NOT EXISTS term_id uuid REFERENCES terms (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS redirects_term_id_idx ON redirects (term_id);

-- +goose Down
DROP INDEX IF EXISTS redirects_term_id_idx;
ALTER TABLE redirects DROP COLUMN IF EXISTS term_id;

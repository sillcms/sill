-- +goose Up
-- The content model decides which taxonomies exist, so the table checks only the
-- form of the key.
ALTER TABLE terms DROP CONSTRAINT IF EXISTS terms_taxonomy_check;
ALTER TABLE terms ADD CONSTRAINT terms_taxonomy_check CHECK (taxonomy ~ '^[a-z][a-z0-9_]{0,31}$');

-- +goose Down
ALTER TABLE terms DROP CONSTRAINT IF EXISTS terms_taxonomy_check;
ALTER TABLE terms ADD CONSTRAINT terms_taxonomy_check CHECK (taxonomy IN ('category', 'tag'));

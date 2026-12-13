-- +goose Up
ALTER TABLE languages ADD COLUMN IF NOT EXISTS name text NOT NULL DEFAULT '';
UPDATE languages SET name = CASE WHEN code = 'en' THEN 'English' ELSE upper(code) END WHERE name = '';

-- +goose Down
ALTER TABLE languages DROP COLUMN IF EXISTS name;

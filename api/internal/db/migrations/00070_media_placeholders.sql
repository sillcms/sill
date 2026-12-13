-- +goose Up
-- A blurhash and a dominant colour, computed at upload for opaque JPEG and PNG
-- images, that themes show behind an image until it loads. NULL for other
-- files and for files uploaded before this migration.
ALTER TABLE media ADD COLUMN IF NOT EXISTS blurhash text;
ALTER TABLE media ADD COLUMN IF NOT EXISTS dominant_color text;

-- +goose Down
ALTER TABLE media DROP COLUMN IF EXISTS dominant_color;
ALTER TABLE media DROP COLUMN IF EXISTS blurhash;

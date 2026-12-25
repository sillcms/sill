-- +goose Up
-- Nothing reads this index since the key itself is unique and indexed.
DROP INDEX IF EXISTS entry_links_key_md5;

-- +goose Down
CREATE INDEX IF NOT EXISTS entry_links_key_md5 ON entry_links (md5(key));

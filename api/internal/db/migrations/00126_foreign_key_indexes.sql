-- +goose Up
CREATE INDEX IF NOT EXISTS entry_revisions_author_id ON entry_revisions (author_id);
CREATE INDEX IF NOT EXISTS entries_lang ON entries (lang);

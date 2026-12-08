-- +goose Up
-- Edits to a published entry wait here until they are published, so the live
-- page keeps showing the entries row.
CREATE TABLE IF NOT EXISTS entry_drafts (
    entry_id   uuid PRIMARY KEY REFERENCES entries (id) ON DELETE CASCADE,
    type       text NOT NULL CHECK (type IN ('post', 'page')),
    slug       text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    lang       text NOT NULL REFERENCES languages (code),
    title      text NOT NULL,
    body       jsonb NOT NULL DEFAULT '[]',
    seo        jsonb NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now(),
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS entry_drafts_lang ON entry_drafts (lang);
CREATE INDEX IF NOT EXISTS entry_drafts_updated_by ON entry_drafts (updated_by);

-- +goose Down
DROP TABLE IF EXISTS entry_drafts;

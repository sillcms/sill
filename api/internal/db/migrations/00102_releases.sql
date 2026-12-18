-- +goose Up
-- Releases pin entries so a group of changes can go live together.
CREATE TABLE IF NOT EXISTS releases (
    id             uuid PRIMARY KEY,
    name           text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
    owner_id       uuid REFERENCES users (id) ON DELETE SET NULL,
    status         text NOT NULL DEFAULT 'open'
                   CHECK (status IN ('open', 'scheduled', 'publishing', 'published', 'failed')),
    publish_at     timestamptz,
    failure_reason text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS releases_owner_id ON releases (owner_id);
CREATE INDEX IF NOT EXISTS releases_status_created ON releases (status, created_at DESC);

CREATE TABLE IF NOT EXISTS release_entries (
    release_id     uuid NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
    entry_id       uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('new', 'update')),
    pinned_version integer NOT NULL,
    pinned_terms_version integer NOT NULL,
    title          text NOT NULL,
    slug           text NOT NULL,
    body           jsonb NOT NULL,
    seo            jsonb NOT NULL,
    cover_media_id uuid,
    excerpt        text NOT NULL DEFAULT '',
    added_by       uuid REFERENCES users (id) ON DELETE SET NULL,
    added_at       timestamptz NOT NULL DEFAULT now(),
    -- release_status copies the release state so this partial unique index can
    -- keep one entry in at most one open or scheduled release across releases.
    release_status text NOT NULL CHECK (release_status IN ('open', 'scheduled', 'publishing', 'published', 'failed')),
    PRIMARY KEY (release_id, entry_id)
);
CREATE INDEX IF NOT EXISTS release_entries_entry_id ON release_entries (entry_id);
CREATE INDEX IF NOT EXISTS release_entries_added_by ON release_entries (added_by);
CREATE UNIQUE INDEX IF NOT EXISTS release_entries_one_active
    ON release_entries (entry_id) WHERE release_status IN ('open', 'scheduled');

-- +goose Down
DROP TABLE IF EXISTS release_entries;
DROP TABLE IF EXISTS releases;

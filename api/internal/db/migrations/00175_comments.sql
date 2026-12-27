-- +goose Up
-- Comments belong to one entry and thread one level deep: every reply names
-- the first comment of the same entry. source and original_id stay for
-- imports from another system.
CREATE TABLE IF NOT EXISTS comments (
    id               uuid PRIMARY KEY,
    entry_id         uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    parent_id        uuid,
    name             text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    email            text CHECK (char_length(email) <= 254 AND email = lower(email) AND email !~ '^\s|\s$'),
    body             text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 5000),
    state            text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'spam', 'trash')),
    version          integer NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    state_changed_at timestamptz NOT NULL DEFAULT now(),
    source           text NOT NULL DEFAULT '' CHECK (char_length(source) <= 100),
    original_id      text NOT NULL DEFAULT '' CHECK (char_length(original_id) <= 255),
    original_date    timestamptz,
    UNIQUE (id, entry_id),
    CONSTRAINT comments_parent_same_entry FOREIGN KEY (parent_id, entry_id)
        REFERENCES comments (id, entry_id) ON DELETE CASCADE,
    CHECK (parent_id <> id)
);
CREATE INDEX IF NOT EXISTS comments_entry_state_created ON comments (entry_id, state, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS comments_state_created ON comments (state, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS comments_parent_entry ON comments (parent_id, entry_id);
CREATE INDEX IF NOT EXISTS comments_email_lower ON comments (lower(email)) WHERE email IS NOT NULL;
CREATE INDEX IF NOT EXISTS comments_state_changed ON comments (state, state_changed_at) WHERE state IN ('spam', 'trash');
CREATE UNIQUE INDEX IF NOT EXISTS comments_source_original ON comments (source, original_id)
    WHERE source <> '' AND original_id <> '';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION comments_parent_is_root() RETURNS trigger AS $$
BEGIN
    IF NEW.parent_id IS NULL THEN
        RETURN NEW;
    END IF;
    -- A stored comment never becomes a reply: two such changes at the same time
    -- could each miss the other.
    IF TG_OP = 'UPDATE' AND NEW.parent_id IS DISTINCT FROM OLD.parent_id
        OR EXISTS (SELECT 1 FROM comments
            WHERE (id = NEW.parent_id AND parent_id IS NOT NULL) OR parent_id = NEW.id) THEN
        RAISE EXCEPTION 'comments thread one level deep';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS comments_parent_is_root ON comments;
CREATE TRIGGER comments_parent_is_root BEFORE INSERT OR UPDATE ON comments
    FOR EACH ROW EXECUTE FUNCTION comments_parent_is_root();

ALTER TABLE entries ADD COLUMN IF NOT EXISTS comments_closed boolean NOT NULL DEFAULT false;
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS comments_closed boolean NOT NULL DEFAULT false;
ALTER TABLE entry_revisions ADD COLUMN IF NOT EXISTS comments_closed boolean NOT NULL DEFAULT false;
ALTER TABLE release_entries ADD COLUMN IF NOT EXISTS comments_closed boolean NOT NULL DEFAULT false;

ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS comments jsonb NOT NULL DEFAULT '{"enabled": false, "types": [], "blocked_words": []}'
    CHECK (jsonb_typeof(comments) = 'object');

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS comments;
ALTER TABLE release_entries DROP COLUMN IF EXISTS comments_closed;
ALTER TABLE entry_revisions DROP COLUMN IF EXISTS comments_closed;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS comments_closed;
ALTER TABLE entries DROP COLUMN IF EXISTS comments_closed;
DROP TRIGGER IF EXISTS comments_parent_is_root ON comments;
DROP FUNCTION IF EXISTS comments_parent_is_root();
DROP TABLE IF EXISTS comments;

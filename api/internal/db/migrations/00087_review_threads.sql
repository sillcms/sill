-- +goose Up
-- A review thread is anchored to quoted text in one body block of an entry.
-- state stores only open or resolved; text_changed and outdated are derived
-- from the current draft when threads are read.
CREATE TABLE IF NOT EXISTS review_threads (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    entry_id     uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    anchor_block text NOT NULL,
    anchor_quote text NOT NULL,
    anchor_start integer NOT NULL CHECK (anchor_start >= 0),
    anchor_end   integer NOT NULL CHECK (anchor_end >= anchor_start),
    state        text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'resolved')),
    created_by   uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    resolved_by  uuid REFERENCES users (id) ON DELETE SET NULL,
    resolved_at  timestamptz
);
CREATE INDEX IF NOT EXISTS review_threads_entry_id ON review_threads (entry_id, created_at);
CREATE INDEX IF NOT EXISTS review_threads_created_by ON review_threads (created_by);
CREATE INDEX IF NOT EXISTS review_threads_resolved_by ON review_threads (resolved_by);

CREATE TABLE IF NOT EXISTS review_comments (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    thread_id  uuid NOT NULL REFERENCES review_threads (id) ON DELETE CASCADE,
    author_id  uuid REFERENCES users (id) ON DELETE SET NULL,
    body       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS review_comments_thread_id ON review_comments (thread_id, created_at);
CREATE INDEX IF NOT EXISTS review_comments_author_id ON review_comments (author_id);

-- +goose Down
DROP TABLE IF EXISTS review_comments;
DROP TABLE IF EXISTS review_threads;

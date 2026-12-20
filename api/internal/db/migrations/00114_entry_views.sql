-- +goose Up
-- entry_views: saved filter sets for the entries list. A row with a null
-- owner_id is shared with everyone who can read entries; any other row
-- belongs to its owner alone. config is the list's search, filters, sort and
-- columns as the admin wrote them.
CREATE TABLE IF NOT EXISTS entry_views (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id   uuid REFERENCES users (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    config     jsonb NOT NULL CHECK (jsonb_typeof(config) = 'object'),
    created_by uuid REFERENCES users (id) ON DELETE SET NULL,
    updated_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS entry_views_owner_idx ON entry_views (owner_id);
CREATE INDEX IF NOT EXISTS entry_views_created_by_idx ON entry_views (created_by);
CREATE INDEX IF NOT EXISTS entry_views_updated_by_idx ON entry_views (updated_by);
-- A name is unique among one owner's views, and among the shared views.
CREATE UNIQUE INDEX IF NOT EXISTS entry_views_name_idx
    ON entry_views (coalesce(owner_id, '00000000-0000-0000-0000-000000000000'::uuid), lower(name));

-- entry_view_defaults: the view each user's entries list opens with.
CREATE TABLE IF NOT EXISTS entry_view_defaults (
    user_id uuid PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    view_id uuid NOT NULL REFERENCES entry_views (id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS entry_view_defaults_view_idx ON entry_view_defaults (view_id);

-- entry_list_columns: the columns one user shows in the entries list, for one
-- content type ('all' when the list is not narrowed to a type).
CREATE TABLE IF NOT EXISTS entry_list_columns (
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    content_type text NOT NULL CHECK (content_type IN ('all', 'post', 'page')),
    columns      jsonb NOT NULL CHECK (jsonb_typeof(columns) = 'array'),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, content_type)
);

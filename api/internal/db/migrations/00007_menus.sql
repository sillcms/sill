-- +goose Up
CREATE TABLE menus (
    id         uuid PRIMARY KEY,
    location   text NOT NULL CHECK (location ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND char_length(location) <= 100),
    lang       text NOT NULL REFERENCES languages (code),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (location, lang)
);

CREATE TABLE menu_items (
    id        uuid PRIMARY KEY,
    menu_id   uuid NOT NULL REFERENCES menus (id) ON DELETE CASCADE,
    parent_id uuid REFERENCES menu_items (id) ON DELETE CASCADE,
    position  integer NOT NULL,
    label     text NOT NULL,
    entry_id  uuid REFERENCES entries (id) ON DELETE CASCADE,
    url       text CHECK (url IS NULL OR left(url, 1) = '/' OR url ~* '^https?://[^[:space:]/]+'),
    new_tab   boolean NOT NULL DEFAULT false,
    CHECK ((entry_id IS NULL) <> (url IS NULL))
);
CREATE INDEX menu_items_menu_order ON menu_items (menu_id, parent_id, position);

-- +goose Down
DROP TABLE menu_items;
DROP TABLE menus;

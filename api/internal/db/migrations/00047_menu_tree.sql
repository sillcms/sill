-- +goose Up
ALTER TABLE menus ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '';

-- An entry item whose entry was deleted keeps kind 'entry' with a NULL
-- entry_id, so editors see a broken link instead of losing the item.
ALTER TABLE menu_items ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'entry';
UPDATE menu_items SET kind = 'url' WHERE url IS NOT NULL AND kind <> 'url';

ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_check;
ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_kind_check;
ALTER TABLE menu_items ADD CONSTRAINT menu_items_kind_check CHECK (
    (kind = 'entry' AND url IS NULL)
    OR (kind = 'url' AND entry_id IS NULL AND url IS NOT NULL)
    OR (kind = 'heading' AND entry_id IS NULL AND url IS NULL)
);

ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_entry_id_fkey;
ALTER TABLE menu_items ADD CONSTRAINT menu_items_entry_id_fkey
    FOREIGN KEY (entry_id) REFERENCES entries (id) ON DELETE SET NULL;

-- +goose Down
DELETE FROM menu_items WHERE url IS NULL AND entry_id IS NULL;
ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_entry_id_fkey;
ALTER TABLE menu_items ADD CONSTRAINT menu_items_entry_id_fkey
    FOREIGN KEY (entry_id) REFERENCES entries (id) ON DELETE CASCADE;
ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_kind_check;
ALTER TABLE menu_items DROP CONSTRAINT IF EXISTS menu_items_check;
ALTER TABLE menu_items ADD CONSTRAINT menu_items_check CHECK ((entry_id IS NULL) <> (url IS NULL));
ALTER TABLE menu_items DROP COLUMN IF EXISTS kind;
ALTER TABLE menus DROP COLUMN IF EXISTS description;

-- +goose Up
-- What a language without a published translation of an entry shows: hide
-- (404, left out of lists) or default (the default language's version).
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS post_language_fallback text NOT NULL DEFAULT 'hide'
    CHECK (post_language_fallback IN ('hide', 'default'));
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS page_language_fallback text NOT NULL DEFAULT 'hide'
    CHECK (page_language_fallback IN ('hide', 'default'));

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS page_language_fallback;
ALTER TABLE site_settings DROP COLUMN IF EXISTS post_language_fallback;

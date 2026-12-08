-- +goose Up
ALTER TABLE media ADD COLUMN IF NOT EXISTS caption text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS media_translations (
    media_id   uuid NOT NULL REFERENCES media (id) ON DELETE CASCADE,
    lang       text NOT NULL REFERENCES languages (code),
    alt        text NOT NULL DEFAULT '',
    caption    text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (media_id, lang)
);

CREATE INDEX IF NOT EXISTS media_translations_media_id_idx ON media_translations (media_id);
CREATE INDEX IF NOT EXISTS media_translations_lang_idx ON media_translations (lang);

-- +goose Down
DROP TABLE IF EXISTS media_translations;
ALTER TABLE media DROP COLUMN IF EXISTS caption;

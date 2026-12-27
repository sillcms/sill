-- +goose Up
-- theme is the key of the theme an administrator chose; NULL leaves the choice
-- to the SITE_THEME variable, so existing sites keep the theme they have.
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS theme text CHECK (theme <> '');

-- theme_options holds the option values of every theme, not only the chosen
-- one, so switching back restores them. An image option names its file in
-- media_id, every other option has its text in value. Deleting the file removes
-- the row, and the theme goes back to what it shows without that image.
CREATE TABLE IF NOT EXISTS theme_options (
    theme    text NOT NULL,
    option   text NOT NULL,
    value    text NOT NULL DEFAULT '',
    media_id uuid REFERENCES media (id) ON DELETE CASCADE,
    PRIMARY KEY (theme, option),
    CHECK ((media_id IS NULL) = (value <> ''))
);
CREATE INDEX IF NOT EXISTS theme_options_media_id ON theme_options (media_id);

-- +goose Down
DROP TABLE IF EXISTS theme_options;
ALTER TABLE site_settings DROP COLUMN IF EXISTS theme;

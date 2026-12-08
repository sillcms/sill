-- +goose Up
-- One row at most: site-wide values that do not vary by language.
CREATE TABLE IF NOT EXISTS site_settings (
    id                       boolean PRIMARY KEY DEFAULT true CHECK (id),
    google_site_verification text CHECK (google_site_verification ~ '^[A-Za-z0-9_-]{20,100}$'),
    bing_site_verification   text CHECK (bing_site_verification ~ '^[0-9A-Fa-f]{32}$'),
    updated_at               timestamptz NOT NULL DEFAULT now()
);

-- Lets site_language_settings require that the home entry is in the row's language.
CREATE UNIQUE INDEX IF NOT EXISTS entries_id_lang ON entries (id, lang);

CREATE TABLE IF NOT EXISTS site_language_settings (
    lang          text PRIMARY KEY REFERENCES languages (code) ON DELETE CASCADE,
    site_name     text NOT NULL DEFAULT '' CHECK (char_length(site_name) <= 200),
    tagline       text NOT NULL DEFAULT '' CHECK (char_length(tagline) <= 300),
    home_entry_id uuid,
    updated_at    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (home_entry_id, lang) REFERENCES entries (id, lang) ON DELETE SET NULL (home_entry_id)
);
CREATE INDEX IF NOT EXISTS site_language_settings_home_entry ON site_language_settings (home_entry_id, lang);

-- +goose Down
DROP TABLE IF EXISTS site_language_settings;
DROP INDEX IF EXISTS entries_id_lang;
DROP TABLE IF EXISTS site_settings;

-- +goose Up
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_post_title_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_post_title_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_post_description_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_post_description_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_page_title_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_page_title_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_page_description_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_page_description_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_post_noindex boolean NOT NULL DEFAULT false;
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_page_noindex boolean NOT NULL DEFAULT false;
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_category_noindex boolean NOT NULL DEFAULT false;
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_tag_noindex boolean NOT NULL DEFAULT false;
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_share_image_id uuid REFERENCES media (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS site_settings_seo_share_image ON site_settings (seo_share_image_id);

ALTER TABLE site_language_settings ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT ''
    CHECK (char_length(description) <= 300);

-- +goose Down
ALTER TABLE site_language_settings DROP COLUMN IF EXISTS description;
DROP INDEX IF EXISTS site_settings_seo_share_image;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_share_image_id;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_tag_noindex;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_category_noindex;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_page_noindex;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_post_noindex;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_page_description_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_page_title_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_post_description_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_post_title_template;

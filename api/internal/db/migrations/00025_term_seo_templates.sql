-- +goose Up
ALTER TABLE terms ADD COLUMN IF NOT EXISTS seo jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_title_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_title_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_description_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_description_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_category_title_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_category_title_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_category_description_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_category_description_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_tag_title_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_tag_title_template) <= 500);
ALTER TABLE site_settings ADD COLUMN IF NOT EXISTS seo_tag_description_template text NOT NULL DEFAULT ''
    CHECK (char_length(seo_tag_description_template) <= 500);

-- +goose Down
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_tag_description_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_tag_title_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_category_description_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_category_title_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_description_template;
ALTER TABLE site_settings DROP COLUMN IF EXISTS seo_title_template;
ALTER TABLE terms DROP COLUMN IF EXISTS seo;

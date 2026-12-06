-- +goose Up
CREATE TABLE languages (
    code        text PRIMARY KEY,          -- 'en', 'de'
    url_prefix  text NOT NULL DEFAULT '',  -- '' for the default language, 'de' otherwise
    is_default  boolean NOT NULL DEFAULT false,
    active      boolean NOT NULL DEFAULT true,
    direction   text NOT NULL DEFAULT 'ltr' CHECK (direction IN ('ltr', 'rtl'))
);
CREATE UNIQUE INDEX languages_one_default ON languages (is_default) WHERE is_default;
INSERT INTO languages (code, url_prefix, is_default) VALUES ('en', '', true);

-- Scaffold keeps posts and pages in one table; the spec's one-table-per-type
-- collections come with the schema builder.
CREATE TABLE entries (
    id                uuid PRIMARY KEY,
    type              text NOT NULL CHECK (type IN ('post', 'page')),
    slug              text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    lang              text NOT NULL REFERENCES languages (code),
    translation_group uuid NOT NULL,
    status            text NOT NULL DEFAULT 'draft'
                      CHECK (status IN ('draft', 'scheduled', 'published', 'private', 'trash')),
    title             text NOT NULL,
    body              jsonb NOT NULL DEFAULT '[]',  -- Portable Text blocks
    seo               jsonb NOT NULL DEFAULT '{}',  -- title, description, canonical, robots, og_image
    published_at      timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (type, lang, slug),
    UNIQUE (translation_group, lang)
);
CREATE INDEX entries_published ON entries (lang, type, published_at DESC) WHERE status = 'published';

-- One row: when public content last changed. The deploy job compares it with
-- the moment its build started, to catch publishes that land mid-deploy.
CREATE TABLE site_state (
    id                 int PRIMARY KEY CHECK (id = 1),
    content_changed_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO site_state (id) VALUES (1);

CREATE TABLE deploys (
    id          bigserial PRIMARY KEY,
    status      text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    detail      text NOT NULL DEFAULT '',
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

-- +goose Down
DROP TABLE deploys;
DROP TABLE site_state;
DROP TABLE entries;
DROP TABLE languages;

-- +goose Up
-- globals: site-wide fields (address, phone, footer text) edited once and used
-- by themes and text blocks. values maps a language code to that language's
-- value; a language without one falls back to the default language.
CREATE TABLE IF NOT EXISTS globals (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    key        text NOT NULL UNIQUE CHECK (key ~ '^[a-z][a-z0-9_]{0,62}$'),
    label      text NOT NULL CHECK (length(label) BETWEEN 1 AND 100),
    type       text NOT NULL CHECK (type IN ('text', 'long_text', 'link', 'image', 'links')),
    public     boolean NOT NULL DEFAULT true,
    "values"   jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof("values") = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO globals (key, label, type) VALUES
    ('address', 'Address', 'long_text'),
    ('phone', 'Phone', 'text'),
    ('email', 'Email', 'text'),
    ('social_links', 'Social links', 'links'),
    ('footer_text', 'Footer text', 'long_text')
ON CONFLICT (key) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS globals;

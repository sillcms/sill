-- +goose Up
CREATE TABLE terms (
    id                uuid PRIMARY KEY,
    taxonomy          text NOT NULL CHECK (taxonomy IN ('category', 'tag')),
    lang              text NOT NULL REFERENCES languages (code),
    slug              text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    name              text NOT NULL,
    description       text NOT NULL DEFAULT '',
    translation_group uuid NOT NULL,
    parent_id         uuid REFERENCES terms (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    UNIQUE (taxonomy, lang, slug)
);
CREATE INDEX terms_translation_group ON terms (translation_group);
CREATE INDEX terms_parent_id ON terms (parent_id);
CREATE INDEX terms_lang ON terms (lang);

CREATE TABLE entry_terms (
    entry_id uuid NOT NULL REFERENCES entries (id) ON DELETE CASCADE,
    term_id  uuid NOT NULL REFERENCES terms (id) ON DELETE CASCADE,
    PRIMARY KEY (entry_id, term_id)
);
CREATE INDEX entry_terms_term_id ON entry_terms (term_id);

-- +goose Down
DROP TABLE entry_terms;
DROP TABLE terms;

-- +goose Up
ALTER TABLE entries DROP CONSTRAINT IF EXISTS entries_slug_check;
ALTER TABLE entries ADD CONSTRAINT entries_slug_check CHECK (
    slug <> ''
    AND char_length(slug) <= 200
    AND octet_length(slug) <= 200
    AND slug !~ '[[:space:][:cntrl:]]'
    AND position('%' in slug) = 0
    AND position('/' in slug) = 0
    AND position('\' in slug) = 0
    AND position('?' in slug) = 0
    AND position('#' in slug) = 0
    AND slug NOT LIKE '-%'
    AND slug NOT LIKE '%-'
    AND position('--' in slug) = 0
) NOT VALID;

ALTER TABLE entry_drafts DROP CONSTRAINT IF EXISTS entry_drafts_slug_check;
ALTER TABLE entry_drafts ADD CONSTRAINT entry_drafts_slug_check CHECK (
    slug <> ''
    AND char_length(slug) <= 200
    AND octet_length(slug) <= 200
    AND slug !~ '[[:space:][:cntrl:]]'
    AND position('%' in slug) = 0
    AND position('/' in slug) = 0
    AND position('\' in slug) = 0
    AND position('?' in slug) = 0
    AND position('#' in slug) = 0
    AND slug NOT LIKE '-%'
    AND slug NOT LIKE '%-'
    AND position('--' in slug) = 0
) NOT VALID;

ALTER TABLE terms DROP CONSTRAINT IF EXISTS terms_slug_check;
ALTER TABLE terms ADD CONSTRAINT terms_slug_check CHECK (
    slug <> ''
    AND char_length(slug) <= 200
    AND octet_length(slug) <= 200
    AND slug !~ '[[:space:][:cntrl:]]'
    AND position('%' in slug) = 0
    AND position('/' in slug) = 0
    AND position('\' in slug) = 0
    AND position('?' in slug) = 0
    AND position('#' in slug) = 0
    AND slug NOT LIKE '-%'
    AND slug NOT LIKE '%-'
    AND position('--' in slug) = 0
) NOT VALID;


ALTER TABLE entries VALIDATE CONSTRAINT entries_slug_check;
ALTER TABLE entry_drafts VALIDATE CONSTRAINT entry_drafts_slug_check;
ALTER TABLE terms VALIDATE CONSTRAINT terms_slug_check;

-- +goose Down
-- Migrations are forward-only.

-- +goose Up
-- While the site requires approval, a change to a published entry's terms
-- waits in its working draft and goes live with the rest of the draft.
-- has_terms tells a draft whose term set is empty from a draft that leaves the
-- entry's terms as they are; entry_draft_terms holds rows only when it is set.
ALTER TABLE entry_drafts ADD COLUMN IF NOT EXISTS has_terms boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS entry_draft_terms (
    entry_id uuid NOT NULL REFERENCES entry_drafts (entry_id) ON DELETE CASCADE,
    term_id  uuid NOT NULL REFERENCES terms (id) ON DELETE CASCADE,
    PRIMARY KEY (entry_id, term_id)
);
CREATE INDEX IF NOT EXISTS entry_draft_terms_term_id ON entry_draft_terms (term_id);

-- +goose Down
DROP TABLE IF EXISTS entry_draft_terms;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS has_terms;

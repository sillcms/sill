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

-- A draft saved before this migration in another language than its entry
-- gets the term set saveDraft gives it: the live terms in its language.
WITH d AS (
    UPDATE entry_drafts d SET has_terms = true FROM entries e
    WHERE e.id = d.entry_id AND NOT d.has_terms AND d.lang <> e.lang
    RETURNING d.entry_id, d.lang)
INSERT INTO entry_draft_terms (entry_id, term_id)
SELECT d.entry_id, et.term_id FROM d
JOIN entry_terms et ON et.entry_id = d.entry_id
JOIN terms t ON t.id = et.term_id AND t.lang = d.lang
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS entry_draft_terms;
ALTER TABLE entry_drafts DROP COLUMN IF EXISTS has_terms;

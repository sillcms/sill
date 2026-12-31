-- +goose Up
-- The key that signs the visitor comment form tokens, sealed like the other
-- stored secrets. The server makes it on its first start.
CREATE TABLE IF NOT EXISTS comment_form_key (
    one        boolean PRIMARY KEY DEFAULT true CHECK (one),
    key_sealed text NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS comment_form_key;

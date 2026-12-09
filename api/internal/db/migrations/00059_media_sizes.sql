-- +goose Up
-- Resized copies of an uploaded image, written by the media_sizes job, so a
-- page can offer them in srcset.
CREATE TABLE IF NOT EXISTS media_sizes (
    media_id    uuid NOT NULL REFERENCES media (id) ON DELETE CASCADE,
    width       int NOT NULL,
    height      int NOT NULL,
    mime        text NOT NULL,
    size        bigint NOT NULL,
    storage_key text NOT NULL UNIQUE,
    PRIMARY KEY (media_id, width)
);

-- +goose Down
DROP TABLE IF EXISTS media_sizes;

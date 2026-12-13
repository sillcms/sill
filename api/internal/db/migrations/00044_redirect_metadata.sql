-- +goose Up
-- Must agree with redirects.sourceMatchKind.
ALTER TABLE redirects ADD COLUMN IF NOT EXISTS match_kind text NOT NULL
    GENERATED ALWAYS AS (
        CASE WHEN source_path LIKE '%/*' OR strpos(source_path, '/:') > 0 THEN 'pattern' ELSE 'exact' END
    ) STORED;
CREATE INDEX IF NOT EXISTS redirects_match_kind_idx ON redirects (match_kind);

ALTER TABLE redirects ADD COLUMN IF NOT EXISTS created_by uuid REFERENCES users (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS redirects_created_by_idx ON redirects (created_by);

-- One row per redirect per day it was served; rows older than 30 days are pruned.
CREATE TABLE IF NOT EXISTS redirect_hit_days (
    redirect_id uuid NOT NULL REFERENCES redirects (id) ON DELETE CASCADE,
    day         date NOT NULL,
    hits        bigint NOT NULL CHECK (hits >= 0),
    PRIMARY KEY (redirect_id, day)
);
CREATE INDEX IF NOT EXISTS redirect_hit_days_day_idx ON redirect_hit_days (day);

-- +goose Down
DROP TABLE IF EXISTS redirect_hit_days;
DROP INDEX IF EXISTS redirects_created_by_idx;
ALTER TABLE redirects DROP COLUMN IF EXISTS created_by;
DROP INDEX IF EXISTS redirects_match_kind_idx;
ALTER TABLE redirects DROP COLUMN IF EXISTS match_kind;

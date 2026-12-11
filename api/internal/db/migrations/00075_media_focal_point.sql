-- +goose Up
-- The point of an image that must stay in view when a theme crops it, as
-- fractions of the width and height from the top left. Both NULL means the
-- centre; the check keeps the pair set or unset together. A CHECK passes on
-- NULL, so the set branch tests IS NOT NULL to make a half-set pair false.
ALTER TABLE media ADD COLUMN IF NOT EXISTS focal_x double precision;
ALTER TABLE media ADD COLUMN IF NOT EXISTS focal_y double precision;
ALTER TABLE media DROP CONSTRAINT IF EXISTS media_focal_point_check;
ALTER TABLE media ADD CONSTRAINT media_focal_point_check CHECK (
	(focal_x IS NULL AND focal_y IS NULL)
	OR (focal_x IS NOT NULL AND focal_y IS NOT NULL
		AND focal_x BETWEEN 0 AND 1 AND focal_y BETWEEN 0 AND 1)
);

-- +goose Down
ALTER TABLE media DROP CONSTRAINT IF EXISTS media_focal_point_check;
ALTER TABLE media DROP COLUMN IF EXISTS focal_y;
ALTER TABLE media DROP COLUMN IF EXISTS focal_x;

-- +goose Up
CREATE TABLE IF NOT EXISTS network_access (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    mode text NOT NULL CHECK (mode IN ('off', 'watch', 'on')),
    networks jsonb NOT NULL DEFAULT '[]',
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    confirm_by timestamptz,
    former jsonb,
    CHECK ((confirm_by IS NULL) = (former IS NULL))
);
CREATE INDEX IF NOT EXISTS network_access_updated_by ON network_access (updated_by);

-- +goose Down
DROP TABLE IF EXISTS network_access;

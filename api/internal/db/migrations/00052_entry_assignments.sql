-- +goose Up
-- One row per assigned entry: who edits it, who reviews it and when it is due.
CREATE TABLE IF NOT EXISTS entry_assignments (
    entry_id    uuid PRIMARY KEY REFERENCES entries (id) ON DELETE CASCADE,
    editor_id   uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewer_id uuid REFERENCES users (id) ON DELETE SET NULL,
    due_at      timestamptz,
    assigned_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS entry_assignments_editor_id ON entry_assignments (editor_id);
CREATE INDEX IF NOT EXISTS entry_assignments_reviewer_id ON entry_assignments (reviewer_id);
CREATE INDEX IF NOT EXISTS entry_assignments_assigned_by ON entry_assignments (assigned_by);

-- +goose Down
DROP TABLE IF EXISTS entry_assignments;

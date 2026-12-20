-- +goose Up
ALTER TABLE user_preferences
    ADD COLUMN IF NOT EXISTS editor_focus_mode boolean NOT NULL DEFAULT false;

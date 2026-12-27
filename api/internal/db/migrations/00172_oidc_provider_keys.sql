-- +goose Up
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS provider_key text NOT NULL DEFAULT 'main';

-- +goose Down
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS provider_key;

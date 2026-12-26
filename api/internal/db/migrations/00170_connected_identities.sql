-- +goose Up
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS connect_user_id uuid REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS connect_session_id uuid;
CREATE INDEX IF NOT EXISTS oidc_sign_in_states_connect_user_id_idx ON oidc_sign_in_states (connect_user_id);
-- connect_session_id has no foreign key: ending the session must leave the
-- state row, so its callback can be refused instead of disappearing with it.
-- The account that made a provider the owner of the user's email, at most one
-- per user. Provider names can change, so users.email_managed_by cannot tell.
-- Before this migration every account came with the email, and the newest won.
ALTER TABLE user_identities ADD COLUMN IF NOT EXISTS manages_email boolean NOT NULL DEFAULT false;
UPDATE user_identities i SET manages_email = true
	FROM (SELECT DISTINCT ON (user_id) id, user_id FROM user_identities ORDER BY user_id, created_at DESC, id DESC) newest
	JOIN users u ON u.id = newest.user_id AND u.email_managed_by IS NOT NULL
	WHERE i.id = newest.id
		AND NOT EXISTS (SELECT 1 FROM user_identities m WHERE m.user_id = newest.user_id AND m.manages_email);
CREATE UNIQUE INDEX IF NOT EXISTS user_identities_manages_email_idx ON user_identities (user_id) WHERE manages_email;
-- +goose StatementBegin
DO $$
BEGIN
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'oidc_sign_in_states_connect_pair'
			AND conrelid = 'oidc_sign_in_states'::regclass) THEN
		ALTER TABLE oidc_sign_in_states ADD CONSTRAINT oidc_sign_in_states_connect_pair
			CHECK ((connect_user_id IS NULL) = (connect_session_id IS NULL));
	END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX IF EXISTS user_identities_manages_email_idx;
ALTER TABLE user_identities DROP COLUMN IF EXISTS manages_email;
ALTER TABLE oidc_sign_in_states DROP CONSTRAINT IF EXISTS oidc_sign_in_states_connect_pair;
DROP INDEX IF EXISTS oidc_sign_in_states_connect_user_id_idx;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS connect_session_id;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS connect_user_id;

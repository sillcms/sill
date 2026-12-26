-- +goose Up
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS connect_user_id uuid REFERENCES users (id) ON DELETE CASCADE;
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS connect_session_id uuid;
CREATE INDEX IF NOT EXISTS oidc_sign_in_states_connect_user_id_idx ON oidc_sign_in_states (connect_user_id);
-- connect_session_id has no foreign key: ending the session must leave the
-- state row, so its callback can be refused instead of disappearing with it.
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
ALTER TABLE oidc_sign_in_states DROP CONSTRAINT IF EXISTS oidc_sign_in_states_connect_pair;
DROP INDEX IF EXISTS oidc_sign_in_states_connect_user_id_idx;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS connect_session_id;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS connect_user_id;

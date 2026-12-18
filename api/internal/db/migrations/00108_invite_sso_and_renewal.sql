-- +goose Up
-- The invite a single sign-on was started for. Only the id is kept, never the
-- link's token; deleting the invite ends the sign-in it started.
ALTER TABLE oidc_sign_in_states ADD COLUMN IF NOT EXISTS invite_id uuid REFERENCES user_invites (id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS oidc_sign_in_states_invite_id_idx ON oidc_sign_in_states (invite_id);

-- When the invitee of an expired invite asked the inviter for a new one. The
-- inviter hears about it once; a resend or new link clears it.
ALTER TABLE user_invites ADD COLUMN IF NOT EXISTS renewal_requested_at timestamptz;

-- +goose Down
ALTER TABLE user_invites DROP COLUMN IF EXISTS renewal_requested_at;
DROP INDEX IF EXISTS oidc_sign_in_states_invite_id_idx;
ALTER TABLE oidc_sign_in_states DROP COLUMN IF EXISTS invite_id;

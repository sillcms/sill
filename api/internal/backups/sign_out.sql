-- Signs everyone out: ends every session, every link or code that signs in once
-- and the trust in every browser. Deleting a session also deletes its OAuth consents, token grace and
-- passkey challenges. A restore from the admin and scripts/restore.sh both run
-- this file; a dump from an older version has fewer of the tables.
DO $$
DECLARE
	name text;
BEGIN
	FOREACH name IN ARRAY ARRAY['admin_sessions', 'password_reset_tokens', 'email_changes',
		'oauth_authorization_codes', 'oidc_sign_in_states', 'passkey_challenges',
		'trusted_browsers'] LOOP
		IF to_regclass(name) IS NOT NULL THEN
			EXECUTE format('DELETE FROM %I', name);
		END IF;
	END LOOP;
END $$;

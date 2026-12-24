-- pg_temp.revoke_tokens() revokes every API token, app grant, invitation and
-- share link whose hash is not in pg_temp.valid_tokens. A restore from the admin
-- fills that table with the ones that work just before it, so one that had ended
-- stays ended. scripts/restore.sh cannot know them and leaves the table empty.
-- A share link made with a token or an app ends with it.
CREATE TABLE pg_temp.valid_tokens (token_hash bytea);
CREATE FUNCTION pg_temp.revoke_tokens() RETURNS void LANGUAGE plpgsql AS $$
DECLARE
	name text;
BEGIN
	FOREACH name IN ARRAY ARRAY['api_tokens', 'oauth_access_tokens', 'oauth_refresh_tokens'] LOOP
		IF to_regclass(name) IS NOT NULL THEN
			EXECUTE format('DELETE FROM %I t WHERE NOT EXISTS
				(SELECT FROM pg_temp.valid_tokens v WHERE v.token_hash = t.token_hash)', name);
		END IF;
	END LOOP;
	IF to_regclass('user_invites') IS NOT NULL THEN
		UPDATE user_invites t SET revoked_at = now()
			WHERE t.used_at IS NULL AND t.revoked_at IS NULL AND NOT EXISTS
				(SELECT FROM pg_temp.valid_tokens v WHERE v.token_hash = t.token_hash);
	END IF;
	IF to_regclass('preview_links') IS NOT NULL THEN
		UPDATE preview_links t SET revoked_at = now()
			WHERE t.revoked_at IS NULL AND NOT EXISTS
				(SELECT FROM pg_temp.valid_tokens v WHERE v.token_hash = t.token_hash);
	END IF;
END $$;

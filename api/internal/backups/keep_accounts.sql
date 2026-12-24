-- A restore from the admin gives nobody more access than they had just before
-- it. This part runs before pg_restore and copies the accounts and their ways to
-- sign in, which the fence keeps from changing. pg_temp.keep_accounts() applies
-- the copies to the restored tables and compares accounts by id.
CREATE TABLE pg_temp.users_before AS SELECT * FROM users;
CREATE TABLE pg_temp.passkey_handles_before AS SELECT * FROM passkey_handles;
CREATE TABLE pg_temp.passkey_credentials_before AS SELECT * FROM passkey_credentials;
CREATE TABLE pg_temp.user_identities_before AS SELECT * FROM user_identities;
CREATE TABLE pg_temp.user_totp_before AS SELECT * FROM user_totp;
-- The administrator to keep when no other is left: the one who started the
-- restore, or the oldest if that one lost the role while the restore waited.
CREATE TABLE pg_temp.last_administrator AS SELECT u.* FROM users u
	WHERE u.role = 'administrator' AND u.deactivated_at IS NULL
	ORDER BY u.id = (SELECT created_by FROM restore_drills WHERE id = :'run') DESC NULLS LAST, u.created_at, u.id
	LIMIT 1;
CREATE FUNCTION pg_temp.keep_accounts() RETURNS void LANGUAGE plpgsql AS $$
DECLARE
	roles CONSTANT text[] := ARRAY['contributor', 'author', 'editor', 'administrator'];
	kept uuid;
	name text;
BEGIN
	UPDATE users u SET deactivated_at = now()
		WHERE u.deactivated_at IS NULL AND NOT EXISTS
			(SELECT FROM pg_temp.users_before b WHERE b.id = u.id AND b.deactivated_at IS NULL);
	UPDATE users u SET role = b.role FROM pg_temp.users_before b
		WHERE b.id = u.id AND array_position(roles, b.role) < array_position(roles, u.role);
	UPDATE users u SET can_publish = false FROM pg_temp.users_before b
		WHERE b.id = u.id AND u.can_publish AND NOT b.can_publish;
	DELETE FROM passkey_credentials t
		WHERE NOT EXISTS (SELECT FROM pg_temp.passkey_credentials_before b WHERE b.id = t.id);
	WITH ended AS (DELETE FROM user_identities t
		WHERE NOT EXISTS (SELECT FROM pg_temp.user_identities_before b WHERE b.id = t.id) RETURNING user_id)
	UPDATE users SET email_managed_by = NULL WHERE id IN (SELECT user_id FROM ended);

	IF NOT EXISTS (SELECT FROM users u WHERE u.role = 'administrator' AND u.deactivated_at IS NULL
		AND (u.password_hash IS NOT NULL
			OR EXISTS (SELECT FROM passkey_credentials p WHERE p.user_id = u.id)
			OR EXISTS (SELECT FROM user_identities i WHERE i.user_id = u.id))) THEN
		SELECT id INTO kept FROM pg_temp.last_administrator;
	END IF;
	IF kept IS NOT NULL THEN
		-- The backup can hold neither the account nor its picture, and can have
		-- its address on another account.
		UPDATE pg_temp.last_administrator SET avatar_media_id = NULL;
		UPDATE users u SET email = u.id || '.' || u.email FROM pg_temp.last_administrator k
			WHERE u.email = k.email AND u.id <> k.id;
		INSERT INTO users SELECT * FROM pg_temp.last_administrator
			ON CONFLICT (id) DO UPDATE SET role = excluded.role, deactivated_at = NULL, email = excluded.email,
				email_managed_by = excluded.email_managed_by, password_hash = excluded.password_hash,
				password_changed_at = excluded.password_changed_at;
		FOREACH name IN ARRAY ARRAY['passkey_handles', 'passkey_credentials', 'user_identities'] LOOP
			EXECUTE format('DELETE FROM %I WHERE user_id = $1', name) USING kept;
			EXECUTE format('INSERT INTO %I SELECT * FROM pg_temp.%I WHERE user_id = $1', name, name || '_before') USING kept;
		END LOOP;
		-- replaceDatabase logs this message.
		RAISE WARNING 'kept administrator %', kept;
	END IF;

	-- A two-step method only ever holds access back, so everyone keeps the one
	-- they had, with its used recovery codes used.
	DELETE FROM user_totp;
	INSERT INTO user_totp SELECT b.* FROM pg_temp.user_totp_before b JOIN users u ON u.id = b.user_id;
END $$;

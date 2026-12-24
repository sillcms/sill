-- A restore from the admin changes nobody's way to sign in and gives nobody more
-- access than they had just before it. This part runs before pg_restore and
-- copies every table that signing in reads, which the fence keeps from changing.
-- pg_temp.keep_accounts() puts the copies in the restored tables and compares
-- accounts by id. The copies hold password hashes and two-step secrets, so they
-- are temporary tables that end with the transaction.
DO $$
DECLARE
	name text;
BEGIN
	FOREACH name IN ARRAY ARRAY['users', 'user_totp', 'passkey_handles', 'passkey_credentials', 'user_identities',
		'two_factor_policy', 'oidc_policy', 'password_policy', 'session_policy'] LOOP
		EXECUTE format('CREATE TEMP TABLE %I ON COMMIT DROP AS SELECT * FROM %I', name || '_before', name);
	END LOOP;
END $$;
-- Sill refuses a passkey that it marked as cloned.
CREATE TEMP TABLE could_sign_in ON COMMIT DROP AS SELECT u.id FROM users u
	WHERE u.deactivated_at IS NULL AND (u.password_hash IS NOT NULL
		OR EXISTS (SELECT FROM passkey_credentials p WHERE p.user_id = u.id AND NOT p.clone_warning)
		OR EXISTS (SELECT FROM user_identities i WHERE i.user_id = u.id));
-- The administrator to keep when no other is left: the one who started the
-- restore, or the oldest if that one lost the role or every way to sign in while
-- the restore waited.
CREATE TEMP TABLE last_administrator ON COMMIT DROP AS SELECT u.id FROM users u
	WHERE u.role = 'administrator' AND u.deactivated_at IS NULL
	ORDER BY u.id IN (SELECT id FROM pg_temp.could_sign_in) DESC,
		u.id = (SELECT created_by FROM restore_drills WHERE id = :'run') DESC NULLS LAST, u.created_at, u.id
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
	IF NOT EXISTS (SELECT FROM users u JOIN pg_temp.could_sign_in b ON b.id = u.id
		WHERE u.role = 'administrator' AND u.deactivated_at IS NULL) THEN
		SELECT id INTO kept FROM pg_temp.last_administrator;
	END IF;

	-- The backup can have an account's address on another account.
	UPDATE users u SET email = u.id || '.' || u.email FROM pg_temp.users_before b
		WHERE b.email = u.email AND b.id <> u.id AND (b.id = kept OR EXISTS (SELECT FROM users k WHERE k.id = b.id));
	IF kept IS NOT NULL THEN
		-- The backup can hold neither the account nor its picture.
		UPDATE pg_temp.users_before SET avatar_media_id = NULL;
		INSERT INTO users SELECT * FROM pg_temp.users_before WHERE id = kept
			ON CONFLICT (id) DO UPDATE SET role = excluded.role, deactivated_at = NULL;
		-- replaceDatabase logs this message.
		RAISE WARNING 'kept administrator %', kept;
	END IF;

	-- Each account's sign-in comes whole from the copies. With only a part of it,
	-- an old password could work without the two-step sign-in that went with it.
	-- An account that is only in the backup was deleted and gets none.
	UPDATE users u SET email = b.email, email_managed_by = b.email_managed_by,
			password_hash = b.password_hash, password_changed_at = b.password_changed_at
		FROM pg_temp.users_before b WHERE b.id = u.id;
	UPDATE users u SET email_managed_by = NULL, password_hash = NULL, password_changed_at = NULL
		WHERE NOT EXISTS (SELECT FROM pg_temp.users_before b WHERE b.id = u.id);
	FOREACH name IN ARRAY ARRAY['user_totp', 'passkey_handles', 'passkey_credentials', 'user_identities'] LOOP
		EXECUTE format('DELETE FROM %I', name);
		EXECUTE format('INSERT INTO %I SELECT b.* FROM pg_temp.%I b JOIN users u ON u.id = b.user_id', name, name || '_before');
	END LOOP;
	FOREACH name IN ARRAY ARRAY['two_factor_policy', 'oidc_policy', 'password_policy', 'session_policy'] LOOP
		EXECUTE format('DELETE FROM %I', name);
		EXECUTE format('INSERT INTO %I SELECT * FROM pg_temp.%I', name, name || '_before');
	END LOOP;
EXCEPTION WHEN OTHERS THEN
	-- PostgreSQL adds the row to the error of a failed constraint, and with it the
	-- password hash. This error leaves that detail out.
	RAISE EXCEPTION 'could not keep the accounts: %', SQLERRM USING ERRCODE = SQLSTATE;
END $$;

-- A restore from the admin changes nobody's way to sign in and gives nobody more
-- access than they had just before it. This part runs before pg_restore and
-- copies every table that signing in reads, the roles, the approval rule, the
-- webhooks with their delivery log, the email settings, whose sender gets the
-- mail that could not be delivered, the edited mail texts, the mails that came
-- back with the marks on their addresses, which daily mails have gone out, who
-- wants them, and the records of who did what: the audit log, the sign-ins with
-- their alerts and the view-as sessions. The network access rule and the counts
-- of the attempts it refused stay those of this server, so a restore cannot open
-- the admin to another network or remove the evidence of one.
-- The sill command writes past the fence. With the tables locked by now, a change
-- it makes from here on waits and then goes into the restored tables.
-- pg_temp.keep_accounts() puts the copies in the restored tables and compares
-- accounts by id. The copies hold password hashes and two-step secrets, so they
-- are temporary tables that end with the transaction.
DO $$
DECLARE
	name text;
BEGIN
	FOREACH name IN ARRAY ARRAY['users', 'roles', 'user_totp', 'passkey_handles', 'passkey_credentials', 'user_identities',
		'two_factor_policy', 'oidc_policy', 'password_policy', 'session_policy', 'webhook_endpoints', 'webhook_deliveries', 'email_settings', 'email_texts', 'sent_mails', 'mail_reports', 'marked_addresses', 'draft_digests', 'notification_preferences', 'site_settings',
		'audit_log', 'login_history', 'sign_in_alerts', 'impersonations', 'network_access', 'network_access_attempts'] LOOP
		EXECUTE format('CREATE TEMP TABLE %I ON COMMIT DROP AS SELECT * FROM %I', name || '_before', name);
	END LOOP;
END $$;
-- Accounts that can sign in whatever the server's settings are: with a password,
-- which no setting turns off, and with a recovery code if two-step sign-in is on.
-- An authenticator app, a passkey and a single sign-on link each depend on a
-- setting that the database does not hold. Sign-in looks for the address in lower
-- case.
CREATE TEMP TABLE could_sign_in ON COMMIT DROP AS SELECT u.id FROM users u
	WHERE u.deactivated_at IS NULL AND u.password_hash IS NOT NULL AND u.email = lower(btrim(u.email))
		AND NOT EXISTS (SELECT FROM user_totp t WHERE t.user_id = u.id AND t.enabled AND t.recovery_code_hashes = '[]');
-- The administrators to keep when no other is sure to be able to sign in: the one
-- who started the restore, and the one with the best way to sign in if that is
-- someone else. Sill refuses a passkey that it marked as cloned.
CREATE TEMP TABLE last_administrators ON COMMIT DROP AS
	WITH administrators AS (SELECT u.id, u.created_at,
			coalesce(u.id = (SELECT created_by FROM restore_drills WHERE id = :'run'), false) AS started_it,
			u.id IN (SELECT id FROM pg_temp.could_sign_in) AS is_sure,
			u.password_hash IS NOT NULL
				OR EXISTS (SELECT FROM passkey_credentials p WHERE p.user_id = u.id AND NOT p.clone_warning)
				OR EXISTS (SELECT FROM user_identities i WHERE i.user_id = u.id) AS has_a_way
		FROM users u WHERE u.role = 'administrator' AND u.deactivated_at IS NULL)
	SELECT id FROM administrators WHERE started_it
	UNION (SELECT id FROM administrators ORDER BY is_sure DESC, has_a_way DESC, started_it DESC, created_at, id LIMIT 1);
-- What a role could do just before the restore, or null when there was no such
-- role. The capabilities of the built-in roles are in the code, which puts them in
-- pg_temp.built_in_capabilities before this script.
CREATE FUNCTION pg_temp.role_capabilities(role text) RETURNS text[] LANGUAGE sql AS $$
	SELECT coalesce((SELECT array_agg(c.capability) FROM pg_temp.built_in_capabilities c WHERE c.role = $1),
		(SELECT r.capabilities FROM pg_temp.roles_before r WHERE r.key = $1))
$$;
-- The lower of the role that an account has in the backup and the one it had just
-- before the restore: the one that can do nothing the other cannot. When each can
-- do something more, or the role of the backup is gone, the account becomes a
-- contributor. It keeps the role from just before when a contributor could do
-- more than that.
CREATE FUNCTION pg_temp.lower_role(backup text, before text) RETURNS text LANGUAGE sql AS $$
	SELECT CASE WHEN pg_temp.role_capabilities(before) <@ pg_temp.role_capabilities(backup) THEN before
		WHEN pg_temp.role_capabilities(backup) <@ pg_temp.role_capabilities(before) THEN backup
		WHEN pg_temp.role_capabilities('contributor') <@ pg_temp.role_capabilities(before) THEN 'contributor'
		ELSE before END
$$;
CREATE FUNCTION pg_temp.keep_accounts() RETURNS void LANGUAGE plpgsql AS $$
DECLARE
	kept uuid[];
	account uuid;
	address text;
	free_address text;
	name text;
	gone text := 'gone-' || gen_random_uuid();
BEGIN
	UPDATE users u SET deactivated_at = now()
		WHERE u.deactivated_at IS NULL AND NOT EXISTS
			(SELECT FROM pg_temp.users_before b WHERE b.id = u.id AND b.deactivated_at IS NULL);
	-- A new role can have the key of one that was deleted since the backup. What the
	-- backup gave the old one goes to a role that is deleted at the end.
	INSERT INTO roles (key, label) VALUES (gone, gone);
	CREATE TEMP TABLE replaced_roles ON COMMIT DROP AS SELECT r.key FROM roles r JOIN pg_temp.roles_before b USING (key)
		WHERE r.created_at <> b.created_at AND NOT EXISTS (SELECT FROM pg_temp.built_in_capabilities c WHERE c.role = r.key);
	UPDATE users SET role = gone WHERE role IN (SELECT key FROM pg_temp.replaced_roles);
	UPDATE user_invites SET role = gone WHERE role IN (SELECT key FROM pg_temp.replaced_roles);
	-- The roles stay as they were just before the restore. Two roles can have
	-- swapped their names since the backup, so the names it has go first. A role
	-- that only the backup has is deleted at the end, when nothing names it.
	UPDATE roles SET label = gen_random_uuid();
	INSERT INTO roles SELECT * FROM pg_temp.roles_before
		ON CONFLICT (key) DO UPDATE SET label = excluded.label, description = excluded.description,
			capabilities = excluded.capabilities, created_at = excluded.created_at, updated_at = excluded.updated_at;
	UPDATE users u SET role = pg_temp.lower_role(u.role, b.role) FROM pg_temp.users_before b
		WHERE b.id = u.id AND b.role <> u.role;
	UPDATE users u SET role = 'contributor' WHERE pg_temp.role_capabilities(u.role) IS NULL;
	UPDATE users u SET can_publish = false FROM pg_temp.users_before b
		WHERE b.id = u.id AND u.can_publish AND NOT b.can_publish;
	IF NOT EXISTS (SELECT FROM users u JOIN pg_temp.could_sign_in b ON b.id = u.id
		WHERE u.role = 'administrator' AND u.deactivated_at IS NULL) THEN
		SELECT array_agg(l.id) INTO kept FROM pg_temp.last_administrators l WHERE NOT EXISTS
			(SELECT FROM users u WHERE u.id = l.id AND u.role = 'administrator' AND u.deactivated_at IS NULL);
	END IF;

	-- The backup can have an account's address on another account, which gets one
	-- that no account has now or is about to get back.
	FOR account, address IN SELECT u.id, u.email FROM users u JOIN pg_temp.users_before b ON b.email = u.email
		WHERE b.id <> u.id AND (b.id = ANY(kept) OR EXISTS (SELECT FROM users k WHERE k.id = b.id)) LOOP
		LOOP
			free_address := gen_random_uuid() || '.' || address;
			EXIT WHEN NOT EXISTS (SELECT FROM users u WHERE u.email = free_address)
				AND NOT EXISTS (SELECT FROM pg_temp.users_before b WHERE b.email = free_address);
		END LOOP;
		UPDATE users u SET email = free_address WHERE u.id = account;
	END LOOP;
	IF kept IS NOT NULL THEN
		-- The backup can hold neither the account nor its picture.
		UPDATE pg_temp.users_before SET avatar_media_id = NULL;
		INSERT INTO users SELECT * FROM pg_temp.users_before WHERE id = ANY(kept)
			ON CONFLICT (id) DO UPDATE SET role = excluded.role, deactivated_at = NULL;
		FOREACH account IN ARRAY kept LOOP
			-- replaceDatabase logs this message.
			RAISE WARNING 'kept administrator %', account;
		END LOOP;
	END IF;

	-- Each account's sign-in comes whole from the copies. With only a part of it,
	-- an old password could work without the two-step sign-in that went with it.
	-- An account that is only in the backup was deleted and gets none.
	-- The time an account has to set up two-step sign-in counts from when it got
	-- its role, so a role it has now keeps that time.
	UPDATE users u SET email = b.email, email_managed_by = b.email_managed_by,
			password_hash = b.password_hash, password_changed_at = b.password_changed_at,
			role_since = CASE WHEN u.role = b.role THEN b.role_since ELSE u.role_since END,
			method_off_since = b.method_off_since,
			two_factor_reminded_at = b.two_factor_reminded_at
		FROM pg_temp.users_before b WHERE b.id = u.id;
	UPDATE users u SET email_managed_by = NULL, password_hash = NULL, password_changed_at = NULL
		WHERE NOT EXISTS (SELECT FROM pg_temp.users_before b WHERE b.id = u.id);
	-- With the digests of the backup, a person could get a second mail for a day.
	FOREACH name IN ARRAY ARRAY['user_totp', 'passkey_handles', 'passkey_credentials', 'user_identities', 'draft_digests', 'sign_in_alerts'] LOOP
		EXECUTE format('DELETE FROM %I', name);
		EXECUTE format('INSERT INTO %I SELECT b.* FROM pg_temp.%I b JOIN users u ON u.id = b.user_id', name, name || '_before');
	END LOOP;
	-- Nobody but the person turns this mail on. The rest of their choices comes from
	-- the backup, so all their email can be on again where they had it off.
	UPDATE notification_preferences p SET email_events = p.email_events - 'drafts.digest'
		WHERE NOT EXISTS (SELECT FROM pg_temp.notification_preferences_before b WHERE b.user_id = p.user_id
			AND (b.email_events ->> 'drafts.digest')::boolean AND (b.email_enabled OR NOT p.email_enabled));
	-- These tables stay as they were, while the accounts come from the backup.
	UPDATE pg_temp.email_settings_before b SET updated_by = NULL
		WHERE b.updated_by IS NOT NULL AND NOT EXISTS (SELECT FROM users u WHERE u.id = b.updated_by);
	UPDATE pg_temp.email_texts_before b SET updated_by = NULL
		WHERE b.updated_by IS NOT NULL AND NOT EXISTS (SELECT FROM users u WHERE u.id = b.updated_by);
	UPDATE pg_temp.audit_log_before b SET user_id = (SELECT id FROM users WHERE id = b.user_id),
			impersonator_id = (SELECT id FROM users WHERE id = b.impersonator_id)
		WHERE NOT EXISTS (SELECT FROM users u WHERE u.id = b.user_id)
			OR b.impersonator_id IS NOT NULL AND NOT EXISTS (SELECT FROM users u WHERE u.id = b.impersonator_id);
	UPDATE pg_temp.login_history_before b SET user_id = NULL
		WHERE b.user_id IS NOT NULL AND NOT EXISTS (SELECT FROM users u WHERE u.id = b.user_id);
	UPDATE pg_temp.network_access_before b SET updated_by = NULL
		WHERE b.updated_by IS NOT NULL AND NOT EXISTS (SELECT FROM users u WHERE u.id = b.updated_by);
	-- The restore signs everyone out, which ends the open view-as sessions. The 30
	-- minutes are auth.ImpersonationLimit.
	UPDATE pg_temp.impersonations_before SET session_id = NULL;
	UPDATE pg_temp.impersonations_before SET
			ended_at = LEAST(t.now, started_at + interval '30 minutes'),
			end_cause = CASE WHEN started_at + interval '30 minutes' <= t.now THEN 'timeout' ELSE 'sign_out' END
		FROM (SELECT clock_timestamp() AS now OFFSET 0) t WHERE ended_at IS NULL;
	FOREACH name IN ARRAY ARRAY['two_factor_policy', 'oidc_policy', 'password_policy', 'session_policy', 'webhook_endpoints', 'webhook_deliveries', 'email_settings', 'email_texts', 'sent_mails', 'mail_reports', 'marked_addresses',
		'audit_log', 'login_history', 'impersonations', 'network_access', 'network_access_attempts'] LOOP
		EXECUTE format('DELETE FROM %I', name);
		EXECUTE format('INSERT INTO %I SELECT * FROM pg_temp.%I', name, name || '_before');
	END LOOP;
	DELETE FROM roles r WHERE NOT EXISTS (SELECT FROM pg_temp.roles_before b WHERE b.key = r.key);
	INSERT INTO site_settings (id, require_approval) SELECT id, require_approval FROM pg_temp.site_settings_before
		ON CONFLICT (id) DO UPDATE SET require_approval = excluded.require_approval;
EXCEPTION WHEN OTHERS THEN
	-- PostgreSQL adds the row to the error of a failed constraint, and with it the
	-- password hash. This error leaves that detail out.
	RAISE EXCEPTION 'could not keep the accounts: %', SQLERRM USING ERRCODE = SQLSTATE;
END $$;

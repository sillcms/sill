# Backups

A CMS backup has two parts: a PostgreSQL database dump and the uploaded media files. The database contains entries, terms, menus, users, API token hashes, redirects, media metadata, revisions, publish state and River job tables. Uploaded file bytes live outside the database: in `MEDIA_DIR` when `MEDIA_DRIVER=local`, or in the S3-compatible bucket when `MEDIA_DRIVER=s3`.

The scripts use `pg_dump`, `pg_restore` and `psql`. Install PostgreSQL client tools of the same major version as the server or newer. Use a minor release from August 2025 or later (18, 17.6, 16.10, 15.14, 14.19 or 13.22): in older ones, a backup file that someone changed can run commands on the computer that restores it. The scripts read database URLs from the environment. Those URLs contain passwords, and the scripts never print them or put them on a command line, where they would be visible in the process list.

## Back up from the admin API

Administrators can take, download, drill and restore backups through the admin API (`/api/v1/admin/backups`, see the [API reference](../reference/api.md)). The API server runs `pg_dump`, `pg_restore` and `psql` itself; the Docker image includes them. Backup files go to `BACKUP_DIR` (`/data/backups` in the image, a `backups` volume in compose), which is never served publicly, and are deleted after `BACKUP_RETENTION`. Set `BACKUP_INTERVAL`, for example `24h`, for scheduled backups.

These backups hold the database only, like the scripts below. A drill restores a backup into a scratch database on the same server, so the database user needs `CREATEDB`; it also checks that every media file the backup lists can still be read. A restore over the live site needs the confirmation phrase from its preview. It turns on maintenance mode, stops writes (API writes answer `503`, other job queues pause, and it waits for running jobs and open transactions), signs everyone out, backs up the current site first and runs in one transaction. If pg_restore fails, the run is marked failed; a lost commit acknowledgment can leave the transaction outcome unknown. A backup, drill or restore that loses the database session holding its lock stops and is marked failed. If the server stops mid-restore, or the restore loses its lock or a last step fails, writes stay stopped, and reads too if the server stopped while it was replacing the database, until a running server, which tries every minute, has ended a restore that still runs, lifted the write stop and put maintenance mode back. If the backup of the current site had already started, no session is accepted in the meantime and that server signs everyone out first; before that point, sessions that are still open stay valid. The server logs `backups.recover_waiting` while a backup, a drill or the database session of a stopped server still holds the lock. It refuses a backup whose applied migrations differ from the site's.

While the restore stops running work and backs up the current site, reads still answer. While it replaces the database, every API server refuses them too: each request to the admin API, the public API, the OAuth endpoints and `/mcp` answers `503` with `Retry-After: 300`. `/healthz` and `/readyz` keep answering, so your host has no reason to restart the server. Visitors still get the maintenance page. The backup screen, and any admin page opened during that time, loads again by itself when the restore ends. The API reference lists [what answers during a restore](../reference/api.md#what-answers-during-a-restore).

Before it replaces anything, the restore locks all the tables it will replace in one step. It lets go and tries again for up to a minute if something still uses one of them, such as a long query or an open `psql` transaction. If that does not end in time, the restore fails and the site keeps its current database. Stop whatever holds the table, then start the restore again.

A restore ends every session, password-reset link, email-confirmation link and unfinished sign-in, and the trust in every browser: people who use two-step sign-in give their second step again at the next sign-in. An API token, connected app, invitation or share link works after the restore only if it is in the backup and still worked just before the restore: one that was revoked or used up after the backup, or whose user was deactivated, stays ended. A share link made with a token or an app ends with it.

Accounts come from the backup, but a restore changes nobody's way to sign in and gives nobody more access than just before it. Sill compares accounts by id:

- An account signs in as it did just before the restore: with the same email address, password, two-step sign-in, unused recovery codes, passkeys and single sign-on links. A password that was changed after the backup stays changed.
- An account that was deactivated or deleted after the backup is deactivated after the restore. A deleted one also comes back without a password or any other way to sign in, and with a random id in front of its email address if another account has that address now.
- An account keeps the lower of its two roles, and a publishing right that was withdrawn stays withdrawn.
- The [roles you made](admin.md#make-a-role), and what each may do, stay as they were just before the restore. An account becomes a contributor when its two roles each allow something that the other doesn't, or when its role in the backup was deleted since. If even that would let it do something it could not do just before the restore, it keeps the role it had then.
- The rules on the Security page (passwords, two-step sign-in with the methods that count and the choice to trust a browser, single sign-on and session length), and the dates by which people have to set up two-step sign-in, stay as they were just before the restore. So do the setting that entries need an approved review, the list of webhooks with its delivery log, and the [email settings](email.md): the sender, the reply-to address, which notifications send mail and the [texts of the mails](email.md#change-what-a-mail-says). A text that you edited after the backup stays, and one that you restored since then stays the built-in one. The list of mail that was [not delivered](email.md#see-what-was-not-delivered), returned mail included, and the [marked addresses](email.md#marked-addresses) stay as well: a mark that was taken off after the backup stays off. Nobody gets the [daily list of agents' drafts](email.md#daily-list-of-agents-drafts) a second time on the day of a restore, and a restore turns it on for nobody who had it off, on its own or with all their email. The rest of a person's email preferences comes from the backup. If the review setting is off now but was on in the backup, an entry the backup holds as scheduled goes live at its time without a review. The allowed-networks rule and the counts of refused network attempts stay with this server too; `scripts/restore.sh` restores the rule with the rest of the dump.
- The records of who did what stay as well: the [audit log](admin.md#read-the-audit-log), the login history with its alerts and the list of people who viewed the admin as somebody else. The restore takes nothing out of them, and a row about somebody the backup does not have keeps the text without the link to the person. Only the sign-in alerts of such a person go, with their account.

All other settings and the content come from the backup, and with it who each entry belongs to: an author whose entry was given to somebody else since has it back.

Don't run `sill` commands that write to the database during a restore: what they add after the backup of the current site is lost. `sill user set-role` and `sill user reset-two-factor` never give access back: a lowered role and a removed two-step sign-in stay. A role you raise while the current site is still being backed up is lost if the backup has the lower one. While the restore replaces the database they wait for it and then change the restored account. After 10 seconds they stop with an error and change nothing; run them again when the restore has finished.

Before it finishes, a restore checks that one of the active administrators in the backup can still sign in. Only a password counts, together with an unused recovery code if the account uses two-step sign-in. An authenticator app, a passkey or a single sign-on link does not count, because each depends on the server's settings. If nobody passes the check:

- The administrator who started the restore stays one.
- If that person does not pass the check either, or lost the role while the restore waited, the oldest administrator from just before the restore who passes it stays one too.
- If there is none and the person who started the restore lost the role, the oldest administrator with any way to sign in stays one.

The server logs `backups.administrator_kept` with the `user_id` for each account that stays an administrator this way although the backup gives it a lower role, has it deactivated or does not have it. Check under Users whether it should keep the role.

When you undo a restore by restoring the backup it took first, accounts that did not exist in between are deactivated and have no password; reactivate them under Users and send each a password reset. Before you restore an older backup, [copy the media files](#keep-the-newer-media-files) too.

When a server stops during a backup, that backup is marked failed. If its file was already stored, the file is complete and stays in `BACKUP_DIR` for `BACKUP_RETENTION`, like any other. The scratch database of a drill that was interrupted is dropped when a server starts or within an hour. Sill marks each scratch database with a comment when it creates it and drops only databases that carry its own mark. Unfinished dumps that a stopped server left in the temporary directory or in `BACKUP_DIR` are deleted once they are 6 hours old. If the server cannot finish an interrupted restore, the site stays in maintenance mode with writes stopped, and the server logs `backups.unfence_failed` with the restore's `run_id` on every attempt. That also holds when a newer restore ends in the meantime. Scheduled backups still run.

When several API servers run, stop all but one before restoring. The server running the restore waits for every write it already accepted, but another server can accept a request just before the restore starts and save it a moment later, and the restore would discard that change. To enforce this, each API server registers a heartbeat before starting workers or HTTP listeners, then refreshes it every 5 seconds. Registration is refused while a restore holds the write fence; a starting server retries every 5 seconds for up to 10 minutes, then exits. Refreshes have a five-second deadline. A failed refresh is retried every second, so a short database outage passes unnoticed, but once 20 seconds have passed since the last successful refresh was sent, the process exits without deleting its row, rather than continuing to accept writes while its heartbeat expires. Restart the server after database access is restored. A clean shutdown deletes the row only after every HTTP server and job has stopped; a timed-out shutdown leaves it to expire. The preview lists every other server whose heartbeat is under 30 seconds old, a restore request answers `409` while there is one, and the restore job checks both before maintenance mode and after raising the write fence, before signing users out or backing up the current site. A server that crashed stops blocking restores 30 seconds after its last heartbeat. When you are sure the other servers take no writes, an administrator can send `"force": true` with the restore to skip this check. Before each heartbeat, every server checks whether the database is about to be replaced, and refuses reads if it is. The restore replaces nothing until each other server has sent a heartbeat for a check made after the backup of the current site, usually within 5 seconds. It waits up to 30 seconds for a server that stopped without a clean shutdown.

## Production: point-in-time recovery

The admin backups and `scripts/backup.sh` are logical snapshots: each holds the database as it was when the dump started. With `BACKUP_INTERVAL=24h` and every dump copied to another host, a disk failure can lose about a day of edits. The compose file keeps `BACKUP_DIR` in a volume on the same machine as the database, so without that copy the same failure can take the backups too. Point-in-time recovery closes that gap. PostgreSQL's write-ahead log (WAL) is archived continuously next to a physical base backup, and you can restore to any moment the archive covers, such as just before a mistaken delete.

Use both in production:

- **Managed PostgreSQL:** find out whether your provider and plan include point-in-time recovery, whether it is on, and how far back it reaches. Do one trial restore.
- **Self-hosted PostgreSQL:** archive WAL to storage off the database host with a tool made for it, such as pgBackRest or WAL-G. The compose file does not set this up: `archive_mode` is off. A `pg_dump` file can't serve as the base backup.
- **Logical dumps:** keep taking them, and copy them off the database host. They restore into another server or PostgreSQL version, and Sill can drill them.

Recover into a new database server rather than over the old one. Stop the API first: an upload that it accepts during the recovery would be lost. Recover the database, and `MEDIA_DIR` or the bucket to the same moment, because uploaded media are not in the WAL. That needs versioned media storage or backups, because replacing a file overwrites it. A file that was being replaced at that very moment can still differ from its record, so compare every recovered file with the `sha256` of its row in the `media` table, and bring back the matching version where they differ. Then run the command below, point `DATABASE_URL` at the recovered server and start the API with [email and single sign-on off](#check-the-accounts-afterwards).

In static mode visitors still get the files of the last build, which can hold content from after that moment. Publish the site again from Publishing in the admin, or with `POST /api/v1/admin/deploys`, and check it before you reopen it.

The recovered database also holds the sessions, API tokens and share links of that moment, including any that ended since. If a backup was running at that moment, it still says so. Run this command from a checkout of Sill, with `PGHOST`, `PGUSER`, `PGPASSWORD` and `PGDATABASE` set for the recovered server:

```sh
psql -1 -v ON_ERROR_STOP=1 -f api/internal/backups/sign_out.sql \
  -f api/internal/backups/revoke_tokens.sql -c 'SELECT pg_temp.revoke_tokens()' \
  -f api/internal/backups/purge_site.sql \
  -f api/internal/backups/publishing_off.sql -c 'SELECT pg_temp.publishing_off()' \
  -c "UPDATE backups SET status = 'failed', error = 'the backup stopped before it finished', finished_at = now() WHERE status = 'running'"
```

It signs everyone out, ends the trust in every browser, revokes all tokens and links, clears the shared page cache in Redis when the API starts, switches [publishing to a connected host](publish-to-cloudflare-pages.md) off, and keeps the server from deleting that backup's file later. Then go through [what to check](#check-the-accounts-afterwards), as after a restored dump. Do the same for a copy of the database that uses the same `BACKUP_DIR`.

## Run a backup

Export `DATABASE_URL` for the database being backed up. For the compose deployment, derive it from `POSTGRES_PASSWORD` without executing the rest of `.env`:

```sh
POSTGRES_PASSWORD=$(sed -n 's/^POSTGRES_PASSWORD=//p' .env | tail -n 1)
export DATABASE_URL="postgres://cms:${POSTGRES_PASSWORD}@127.0.0.1:5442/cms?sslmode=disable"
```

For another deployment, set `DATABASE_URL` to a reachable PostgreSQL URL instead. When `MEDIA_DRIVER` or `MEDIA_DIR` differ from the defaults, export those settings too; the backup script uses them for its media reminder. Then choose a directory for backup files:

```sh
mkdir -p backups
scripts/backup.sh backups
```

The script writes a compressed custom-format dump named like `cms-backup-20261208T094225Z.dump`.

When `MEDIA_DRIVER` is empty or `local`, the script also writes a `cms-backup-<timestamp>-media.txt` reminder. The database dump does not contain the media files, so back up `MEDIA_DIR` with the same schedule. In the compose deployment the files are in the `media` volume, not in the API container image. With `MEDIA_DRIVER=s3`, use the bucket provider's versioning, replication or backup feature; database restores do not recreate bucket objects.

Back up at least daily and before every upgrade that runs migrations. Choose the exact interval from how much content you can afford to lose. Keep several recent copies, for example seven daily copies and four weekly copies, with at least one copy outside the database host. Restrict access to the files: the dump contains all site content and user data.

## Restore a dump

Restore into an empty database first. Create the database with the database owner's normal tools, then run:

```sh
export RESTORE_DATABASE_URL='<target-database-url>'
scripts/restore.sh backups/cms-backup-20261208T094225Z.dump
```

The restore script refuses a target that already contains tables, views, materialized views, sequences or foreign tables. It also refuses the URL currently in `DATABASE_URL`. Add `--force` only when overwriting that database is intentional:

```sh
scripts/restore.sh --force backups/cms-backup-20261208T094225Z.dump
```

With `--force`, `pg_restore` drops objects contained in the dump before recreating them. Objects that exist only in the target are not removed, so an empty scratch database remains the safer restore target. Stop the API before overwriting a live database; writes made during the restore are lost. The script refuses the target while an API server heartbeat is less than 30 seconds old, even with `--force`; after an unclean stop, wait for the heartbeat to age out and run the script again. Start the API after the restore, and its normal startup migration step applies any migrations added after the backup was taken.

A restore from the admin keeps the server's current allowed-network rule; `scripts/restore.sh` restores the rule in the dump like other data. The script signs everyone out and ends the trust in every browser, as a restore from the admin does. Unlike that restore, it also puts back the audit log, the login history and the list of people who viewed the admin as somebody else as they were in the dump, so what they recorded since then is gone. It cannot know which API tokens, connected apps, invitations and share links were revoked after the dump was taken, so it revokes all of them and says so. Create new ones after the restore, or keep the ones in the dump with `--keep-tokens`:

```sh
scripts/restore.sh --keep-tokens backups/cms-backup-20261208T094225Z.dump
```

With `--keep-tokens`, revoke by hand every token and link that ended after the dump was taken; until then it works again.

If comments were deleted by email after the dump was taken, the restore brings them back. Repeat each deletion with `POST /api/v1/admin/comments/delete-by-email` for that address.

When a step fails, the script prints PostgreSQL's error only up to the part that can quote a table row, because a row can hold a password hash or a private entry. The log of the PostgreSQL server has the full error.

The script switches publishing to a [connected host](publish-to-cloudflare-pages.md) off, also with `--keep-tokens`, so a copy of the database can't publish over the live site. An administrator turns it on again under **Publishing**.

The script also clears the shared page cache in Redis, if you use one: the next API server to start purges every page in it. A dump of a backup from the admin lists that backup as still running. The script marks it failed in the restored database, so that the server does not delete its file after `BACKUP_RETENTION`. `pg_restore` alone does none of this, so use the script.

After you overwrite a live database, the admin lists only the backups that the dump knows. The files of later backups stay in `BACKUP_DIR` and no server deletes them. Each one is a full copy of the database, so delete the `backups/<id>.dump` files that you no longer need by hand.

Restore the media files or bucket objects that correspond to the same point in time. If the database is restored without matching media files, media rows can point at missing files; if media files are restored without the matching database, objects can exist in storage without a media row.

### Keep the newer media files

Copy the media files or bucket objects before you restore an older backup, and keep the copy until you are sure that you won't go back to the newer database. A file that was uploaded after the backup has no row in the restored database, which looks like a deleted file. If a replacement of that file had failed and was not settled yet, the hourly cleanup job deletes the file, and the newer database then has a row without a file.

### Check the accounts afterwards

The accounts are the ones in the dump, with the email addresses of that time. Anyone can ask for a password reset on the sign-in page, and the mail goes to the address in the database. With **Connect existing accounts by verified email** on, single sign-on finds an account by that address too. So start the API with `MAIL_DRIVER`, `OIDC_ISSUER_URL`, `OIDC_PROVIDERS`, `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` empty until you have checked the addresses. Password resets by email then answer `503`, nobody signs in through a provider, and invitations still work as links that you copy. If you have no password, `sill user reset-link` prints a link for your own account.

The script cannot know what changed after the dump was taken, so it prints this list. Check it as soon as the API runs, then set these variables again and restart the API:

- **Email addresses that were changed:** check these before you turn email on. The old address is back, and a password reset goes to it. Confirm with each person, over a channel you already trust, that they still own the address. If they don't, deactivate the account and invite them at their new address. Someone who used single sign-on accepts that invitation with a password: the deactivated account keeps the link to their provider account, so single sign-on stays refused for them while the old account exists. Deleting it removes the link, but its entries then have no author.
- **Accounts that were deactivated or deleted:** deactivate them again.
- **Roles that were lowered and publishing rights that were withdrawn:** change them again. The roles you made are the ones in the dump: check under **Users**, on the **Roles** tab, what each may do.
- **Passkeys, single sign-on links and two-step methods that were removed or replaced:** they work again. Have the person set a new password first, which removes their single sign-on links. Then an administrator can [reset their two-step verification](admin.md#help-someone-who-lost-their-device), which removes their passkeys. In the other order, someone with the old password could add a passkey in between, and the new password can [keep it](admin.md#what-a-new-password-does-to-passkeys).
- **Passwords that were changed:** the old ones work again. Send a password reset once email is on.
- **Settings that limit access:** the rules on the Security page, the setting that entries need an approved review, and the list of webhooks are the ones in the dump. Set them again, and remove webhooks that you had removed. If the API now runs with another `SESSION_ENCRYPTION_KEY`, [change the signing secret](webhooks.md#change-the-signing-secret) of every webhook.

The script doesn't print one more thing to check before you turn email on: the sender, the reply-to address, the switches and the texts of the mails under **Integrations > Email** are the ones in the dump too. Mail that can't be delivered comes back to the sender address, with the links in it, so make sure that it is still [a mailbox that only administrators read](email.md#use-an-administrators-mailbox). The list of returned mail and the [marked addresses](email.md#marked-addresses) are the ones in the dump as well. Take off the marks that no longer fit; an address that was marked later gets notifications until a mail to it comes back again.

## Move content with an export bundle

A JSON export made with `include_media` is not a full backup: it holds entries, the media they reference, and the default share image and site icon settings, not users, terms, menus, other settings or the rest of the database. It is useful for moving content to another Sill site. Download the export zip, or extract it into a directory, then run:

```sh
cd api
go run ./cmd/sill entries import --dry-run --bundle /path/to/export.zip
go run ./cmd/sill entries import --bundle /path/to/export.zip
```

The import verifies the bundle before writing, including every file's size and SHA-256 from `manifest.json`, and applies the normal upload checks to each media file. It accepts at most 10,000 files and 4 GiB, with `entries.jsonl` up to 256 MiB and up to 200 translations of a media file's texts. A media file whose storage key is not one Sill would give it is refused. When a media ID or storage key in the bundle belongs to the same file already in the target library, the import uses the existing media item rather than duplicating it, and the default share image and site icon settings follow that item; a different file under the same media ID or storage key stops the import. A setting the export does not name leaves the target site's choice as it is. When the media have alt text or captions, both sites need the same default language. Running the same import again writes nothing. When an import stops with an error, media files it already stored stay in storage, where anyone who knows their address can open them, and the error lists those addresses. Entries and media items are added all together or not at all. After an error in the last step, such as a lost connection, they can already be there. In every case, run the import again: it adds what is missing. This does not replace database dumps and media storage backups, which the rest of this guide covers.

## Run the restore drill

The drill proves that the dump can be restored, without touching the test database. It backs up `TEST_DATABASE_URL`, creates a scratch database on the same PostgreSQL server, restores into it, compares the table list, compares exact row counts for every table, compares the applied goose migration versions, and drops the scratch database. It restores with `scripts/restore.sh --exact`, which leaves the sessions and tokens in place so that the row counts match. It still starts the days of the trash again and marks a backup that the dump lists as running failed. Never start the API on a database restored with `--exact`.

Use the per-checkout test database created by `scripts/check.sh`:

```sh
(unset TEST_DATABASE_URL; scripts/check.sh)
db="cms_test_$(pwd | cksum | cut -d' ' -f1)"
export TEST_DATABASE_URL="postgres://cms:cms@localhost:5442/$db?sslmode=disable"
scripts/restore-drill.sh
```

A passing drill ends like this:

```text
restore drill: <count> tables compared; row counts match
restore drill: goose versions match through <version>
restore drill: ok
```

Run the drill after changing backup or restore procedures and on a regular schedule, such as monthly. Investigate any mismatch before relying on the backup schedule; a nonzero exit means the backup or restore failed, or the restored database differs from the source.

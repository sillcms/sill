# Backups

A CMS backup has two parts: a PostgreSQL database dump and the uploaded media files. The database contains entries, terms, menus, users, API token hashes, redirects, media metadata, revisions, publish state and River job tables. Uploaded file bytes live outside the database: in `MEDIA_DIR` when `MEDIA_DRIVER=local`, or in the S3-compatible bucket when `MEDIA_DRIVER=s3`.

The scripts use `pg_dump`, `pg_restore` and `psql`. Install PostgreSQL client tools of the same major version as the server or newer. Use a minor release from August 2025 or later (18, 17.6, 16.10, 15.14, 14.19 or 13.22): in older ones, a backup file that someone changed can run commands on the computer that restores it. The scripts read database URLs from the environment. Those URLs contain passwords, and the scripts never print them or put them on a command line, where they would be visible in the process list.

## Back up from the admin API

Administrators can take, download, drill and restore backups through the admin API (`/api/v1/admin/backups`, see the [API reference](../reference/api.md)). The API server runs `pg_dump`, `pg_restore` and `psql` itself; the Docker image includes them. Backup files go to `BACKUP_DIR` (`/data/backups` in the image, a `backups` volume in compose), which is never served publicly, and are deleted after `BACKUP_RETENTION`. Set `BACKUP_INTERVAL`, for example `24h`, for scheduled backups.

These backups hold the database only, like the scripts below. A drill restores a backup into a scratch database on the same server, so the database user needs `CREATEDB`; it also checks that every media file the backup lists can still be read. A restore over the live site needs the confirmation phrase from its preview. It turns on maintenance mode, stops writes (API writes answer `503`, other job queues pause, and it waits for running jobs and open transactions), signs everyone out, backs up the current site first and runs in one transaction. If pg_restore fails, the run is marked failed; a lost commit acknowledgment can leave the transaction outcome unknown. A backup, drill or restore that loses the database session holding its lock stops and is marked failed. If the server stops mid-restore, or the restore loses its lock or a last step fails, writes stay stopped until a running server, which tries every minute, has ended a restore that still runs, lifted the write stop and put maintenance mode back. If the backup of the current site had already started, no session is accepted in the meantime and that server signs everyone out first; before that point, sessions that are still open stay valid. The server logs `backups.recover_waiting` while a backup, a drill or the database session of a stopped server still holds the lock. It refuses a backup whose applied migrations differ from the site's.

When several API servers run, stop all but one before restoring. The server running the restore waits for every write it already accepted, but another server can accept a request just before the restore starts and save it a moment later, and the restore would discard that change. To enforce this, each API server registers a heartbeat before starting workers or HTTP listeners, then refreshes it every 5 seconds. Registration is refused while a restore holds the write fence; a starting server retries every 5 seconds for up to 10 minutes, then exits. Refreshes have a five-second deadline. A failed refresh is retried every second, so a short database outage passes unnoticed, but once 20 seconds have passed since the last successful refresh was sent, the process exits without deleting its row, rather than continuing to accept writes while its heartbeat expires. Restart the server after database access is restored. A clean shutdown deletes the row only after every HTTP server and job has stopped; a timed-out shutdown leaves it to expire. The preview lists every other server whose heartbeat is under 30 seconds old, a restore request answers `409` while there is one, and the restore job checks both before maintenance mode and after raising the write fence, before signing users out or backing up the current site. A server that crashed stops blocking restores 30 seconds after its last heartbeat. When you are sure the other servers take no writes, an administrator can send `"force": true` with the restore to skip this check.

## Production: point-in-time recovery

The admin backups and `scripts/backup.sh` are logical snapshots: each holds the database as it was when the dump started. With `BACKUP_INTERVAL=24h` and every dump copied to another host, a disk failure can lose about a day of edits. The compose file keeps `BACKUP_DIR` in a volume on the same machine as the database, so without that copy the same failure can take the backups too. Point-in-time recovery closes that gap. PostgreSQL's write-ahead log (WAL) is archived continuously next to a physical base backup, and you can restore to any moment the archive covers, such as just before a mistaken delete.

Use both in production:

- **Managed PostgreSQL:** find out whether your provider and plan include point-in-time recovery, whether it is on, and how far back it reaches. Do one trial restore.
- **Self-hosted PostgreSQL:** archive WAL to storage off the database host with a tool made for it, such as pgBackRest or WAL-G. The compose file does not set this up: `archive_mode` is off. A `pg_dump` file can't serve as the base backup.
- **Logical dumps:** keep taking them, and copy them off the database host. They restore into another server or PostgreSQL version, and Sill can drill them.

Recover into a new database server rather than over the old one, stop the API, point `DATABASE_URL` at the recovered server and start the API again. Uploaded media are not in the WAL, so recover `MEDIA_DIR` or the bucket to the same moment.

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

Restore the media files or bucket objects that correspond to the same point in time. If the database is restored without matching media files, media rows can point at missing files; if media files are restored without the matching database, objects can exist in storage without a media row.

## Move content with an export bundle

A JSON export made with `include_media` is not a full backup: it holds entries and the media they reference, not users, settings, terms, menus or the rest of the database. It is useful for moving content to another Sill site. Download the export zip, or extract it into a directory, then run:

```sh
cd api
go run ./cmd/sill entries import --dry-run --bundle /path/to/export.zip
go run ./cmd/sill entries import --bundle /path/to/export.zip
```

The import verifies the bundle before writing, including every file's size and SHA-256 from `manifest.json`, and applies the normal upload checks to each media file. Media already in the target library with the same content are used rather than duplicated; a different file under the same media ID or storage key stops the import. When the media have alt text or captions, both sites need the same default language. Running the same import again writes nothing. This does not replace database dumps and media storage backups, which the rest of this guide covers.

## Run the restore drill

The drill proves that the dump can be restored, without touching the test database. It backs up `TEST_DATABASE_URL`, creates a scratch database on the same PostgreSQL server, restores into it, compares the table list, compares exact row counts for every table, compares the applied goose migration versions, and drops the scratch database.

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

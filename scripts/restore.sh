#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$script_dir/pg-url.sh"

force=false
while (($#)); do
  case "$1" in
    --force)
      force=true
      shift
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "usage: RESTORE_DATABASE_URL=<database-url> scripts/restore.sh [--force] <dump-file>" >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

if [[ $# -ne 1 ]]; then
  echo "usage: RESTORE_DATABASE_URL=<database-url> scripts/restore.sh [--force] <dump-file>" >&2
  exit 2
fi
if [[ -z "${RESTORE_DATABASE_URL:-}" ]]; then
  echo "restore: RESTORE_DATABASE_URL is required" >&2
  exit 2
fi

dump_file="$1"
target_url="$RESTORE_DATABASE_URL"

if [[ ! -f "$dump_file" ]]; then
  echo "restore: dump file does not exist: $dump_file" >&2
  exit 1
fi
if ! command -v pg_restore >/dev/null 2>&1; then
  echo "restore: pg_restore is required" >&2
  exit 1
fi
if ! command -v psql >/dev/null 2>&1; then
  echo "restore: psql is required" >&2
  exit 1
fi
if ! pg_url_parse TARGET "$target_url"; then
  echo "restore: RESTORE_DATABASE_URL must be a postgres:// or postgresql:// URL" >&2
  exit 2
fi
if [[ -z "$TARGET_DATABASE" ]]; then
  echo "restore: RESTORE_DATABASE_URL must include a database name" >&2
  exit 2
fi

if [[ -n "${DATABASE_URL:-}" && "$target_url" == "$DATABASE_URL" && "$force" != true ]]; then
  echo "restore: target is DATABASE_URL; use --force to overwrite the current database" >&2
  exit 1
fi

heartbeat_table="$(pg_url_exec TARGET psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT to_regclass('server_heartbeats')")"
if [[ -n "$heartbeat_table" ]]; then
  fresh_heartbeats="$(pg_url_exec TARGET psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT count(*) FROM server_heartbeats WHERE last_seen > now() - interval '30 seconds'")"
  if [[ "$fresh_heartbeats" != "0" ]]; then
    echo "restore: a fresh API server heartbeat exists for the target database; stop the API before restoring, and wait up to 30 seconds after an unclean stop" >&2
    exit 1
  fi
fi

object_count="$(pg_url_exec TARGET psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p','v','m','S','f') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'")"
if [[ "$object_count" != "0" && "$force" != true ]]; then
  echo "restore: target database is not empty; use --force to restore into it" >&2
  exit 1
fi

# pg_restore loads entries before it creates the trigger that sets trashed_at,
# so restored trash keeps the backup's clock. The marker row stops the
# server's trash purge from deleting anything until the clock is reset: below
# once the restore succeeds, or by the purge itself if this script stops
# first. The use-list filter keeps a hand-made dump from dropping that marker
# or restoring an old one. Same statements as MarkRestore and FinishRestore in
# api/internal/content/trash_purge.go.
pg_url_exec TARGET psql -w --no-psqlrc -q -v ON_ERROR_STOP=1 \
  -c "CREATE TABLE IF NOT EXISTS trash_restore_marker (one boolean PRIMARY KEY DEFAULT true CHECK (one), created_at timestamptz NOT NULL DEFAULT now())" \
  -c "INSERT INTO trash_restore_marker DEFAULT VALUES ON CONFLICT DO NOTHING"

list_file="$(mktemp "${TMPDIR:-/tmp}/restore-list.XXXXXX")"
if ! pg_restore --list "$dump_file" | awk '
  /^[[:space:]]*;/ || /^[[:space:]]*$/ { print; next }
  {
    skip = 0
    for (i = 4; i < NF; i++) {
      name = $i
      gsub(/^\"|\"$/, "", name)
      sub(/\(\)$/, "", name)
      if (name == "trash_restore_marker" || name ~ /^trash_restore_marker_/) {
        skip = 1
      }
    }
    if (!skip) print
  }
' >"$list_file"; then
  rm -f "$list_file"
  echo "restore: could not prepare the restore list" >&2
  exit 1
fi

# On failure the marker stays: a nonzero exit does not prove the restore
# rolled back (the COMMIT acknowledgment can be lost), and the marker may
# predate this run. The next purge resets the clock and clears it, which at
# worst gives the current trash fresh days.
if ! pg_url_exec TARGET pg_restore -w --dbname "$TARGET_DATABASE" --clean --if-exists --exit-on-error --single-transaction --no-owner --no-privileges --use-list="$list_file" "$dump_file"; then
  rm -f "$list_file"
  exit 1
fi
rm -f "$list_file"

pg_url_exec TARGET psql -w --no-psqlrc -q -v ON_ERROR_STOP=1 --single-transaction \
  -c "DO \$\$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_attribute
    WHERE attrelid = to_regclass('entries') AND attname = 'trashed_at' AND NOT attisdropped) THEN
    UPDATE entries SET trashed_at = now() WHERE status = 'trash';
  END IF;
END
\$\$" \
  -c "DELETE FROM trash_restore_marker"
printf 'restore complete\n'

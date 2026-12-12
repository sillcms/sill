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

object_count="$(pg_url_exec TARGET psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p','v','m','S','f') AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'")"
if [[ "$object_count" != "0" && "$force" != true ]]; then
  echo "restore: target database is not empty; use --force to restore into it" >&2
  exit 1
fi

# pg_restore loads entries before it creates the trigger that sets trashed_at,
# so restored trash keeps the backup's clock and the server's startup purge
# would delete it again. The restore and the clock reset commit together, so
# no crash can come between them. Same statement as restartTrashClockSQL in
# api/internal/backups/pg.go; a dump from before trashed_at restores unchanged.
restart_trash_clock_sql="RESET search_path;
DO \$\$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_attribute
    WHERE attrelid = to_regclass('entries') AND attname = 'trashed_at' AND NOT attisdropped) THEN
    UPDATE entries SET trashed_at = now() WHERE status = 'trash';
  END IF;
END
\$\$"

sql_file="$(mktemp "${TMPDIR:-/tmp}/restore.XXXXXX")"
trap 'rm -f "$sql_file"' EXIT
pg_restore --clean --if-exists --no-owner --no-privileges --file "$sql_file" "$dump_file"
pg_url_exec TARGET psql -w --no-psqlrc --quiet --output /dev/null -v ON_ERROR_STOP=1 --single-transaction \
  --dbname "$TARGET_DATABASE" --file "$sql_file" --command "$restart_trash_clock_sql"
printf 'restore complete\n'

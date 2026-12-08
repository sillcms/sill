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

pg_url_exec TARGET pg_restore -w --dbname "$TARGET_DATABASE" --clean --if-exists --exit-on-error --single-transaction --no-owner --no-privileges "$dump_file"
printf 'restore complete\n'

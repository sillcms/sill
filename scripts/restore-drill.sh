#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$script_dir/pg-url.sh"
cd "$script_dir/.."

if [[ -z "${TEST_DATABASE_URL:-}" ]]; then
  echo "usage: TEST_DATABASE_URL=<test-database-url> scripts/restore-drill.sh" >&2
  exit 2
fi

for command_name in psql pg_dump pg_restore; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "restore drill: $command_name is required" >&2
    exit 1
  fi
done

if ! pg_url_parse SOURCE "$TEST_DATABASE_URL"; then
  echo "restore drill: TEST_DATABASE_URL must be a postgres:// or postgresql:// URL with a database name" >&2
  exit 2
fi
if [[ -z "$SOURCE_DATABASE" ]]; then
  echo "restore drill: TEST_DATABASE_URL must be a postgres:// or postgresql:// URL with a database name" >&2
  exit 2
fi

database_url_with_name() {
  local url="$1"
  local database="$2"
  local scheme rest authority pathquery query

  case "$url" in
    postgres://*)
      scheme="postgres"
      rest="${url#postgres://}"
      ;;
    postgresql://*)
      scheme="postgresql"
      rest="${url#postgresql://}"
      ;;
    *)
      return 2
      ;;
  esac

  if [[ "$rest" != */* ]]; then
    return 2
  fi
  authority="${rest%%/*}"
  pathquery="${rest#*/}"
  if [[ -z "$authority" || -z "$pathquery" || "$pathquery" == \?* ]]; then
    return 2
  fi

  query=""
  if [[ "$pathquery" == *\?* ]]; then
    query="?${pathquery#*\?}"
  fi
  printf '%s://%s/%s%s\n' "$scheme" "$authority" "$database" "$query"
}

scratch_database="cms_restore_drill_$(date +%s)_$$"
if ! scratch_url="$(database_url_with_name "$TEST_DATABASE_URL" "$scratch_database")"; then
  echo "restore drill: TEST_DATABASE_URL must be a postgres:// or postgresql:// URL with a database name" >&2
  exit 2
fi
pg_url_parse SCRATCH "$scratch_url"

work_dir="$(mktemp -d)"
created=false

cleanup() {
  local status=$?
  local cleanup_status=0
  trap - EXIT

  if [[ "$created" == true ]]; then
    if ! pg_url_exec SOURCE psql -w -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS $scratch_database" >/dev/null 2>&1; then
      echo "restore drill: could not drop scratch database $scratch_database" >&2
      cleanup_status=1
    fi
  fi
  if [[ -n "${work_dir:-}" && -d "$work_dir" ]]; then
    if ! rm -r "$work_dir" >/dev/null 2>&1; then
      echo "restore drill: could not remove temporary directory $work_dir" >&2
      cleanup_status=1
    fi
  fi

  if ((status != 0)); then
    exit "$status"
  fi
  exit "$cleanup_status"
}
trap cleanup EXIT

pg_url_exec SOURCE psql -w -v ON_ERROR_STOP=1 -qc "CREATE DATABASE $scratch_database" >/dev/null
created=true

if ! DATABASE_URL="$TEST_DATABASE_URL" scripts/backup.sh "$work_dir" >"$work_dir/backup.out"; then
  cat "$work_dir/backup.out" >&2
  echo "restore drill: backup failed" >&2
  exit 1
fi

shopt -s nullglob
dump_files=("$work_dir"/*.dump)
if [[ ${#dump_files[@]} -ne 1 ]]; then
  echo "restore drill: backup did not write exactly one dump file" >&2
  exit 1
fi

if ! RESTORE_DATABASE_URL="$scratch_url" scripts/restore.sh --exact "${dump_files[0]}" >"$work_dir/restore.out"; then
  cat "$work_dir/restore.out" >&2
  echo "restore drill: restore failed" >&2
  exit 1
fi

# Backups leave out the trash restore marker (as countRows does in
# api/internal/backups/worker.go), so a marker left in the source is not a
# mismatch.
table_list_sql="SELECT quote_ident(schemaname) || '.' || quote_ident(tablename) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema') AND tablename <> 'trash_restore_marker' ORDER BY 1"
source_tables="$(pg_url_exec SOURCE psql -w -v ON_ERROR_STOP=1 -Atqc "$table_list_sql")"
restored_tables="$(pg_url_exec SCRATCH psql -w -v ON_ERROR_STOP=1 -Atqc "$table_list_sql")"
if [[ "$source_tables" != "$restored_tables" ]]; then
  echo "restore drill: table list mismatch" >&2
  printf '%s\n' "$source_tables" >"$work_dir/source-tables.txt"
  printf '%s\n' "$restored_tables" >"$work_dir/restored-tables.txt"
  diff -u "$work_dir/source-tables.txt" "$work_dir/restored-tables.txt" >&2 || true
  exit 1
fi

compared=0
mismatches=0
while IFS= read -r table_name; do
  [[ -n "$table_name" ]] || continue
  source_count="$(pg_url_exec SOURCE psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT count(*) FROM $table_name")"
  restored_count="$(pg_url_exec SCRATCH psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT count(*) FROM $table_name")"
  if [[ "$source_count" != "$restored_count" ]]; then
    echo "restore drill: row count mismatch for $table_name: source=$source_count restored=$restored_count" >&2
    mismatches=$((mismatches + 1))
  fi
  compared=$((compared + 1))
done <<<"$source_tables"

goose_sql="SELECT version_id || ':' || is_applied FROM goose_db_version ORDER BY version_id"
source_goose="$(pg_url_exec SOURCE psql -w -v ON_ERROR_STOP=1 -Atqc "$goose_sql")"
restored_goose="$(pg_url_exec SCRATCH psql -w -v ON_ERROR_STOP=1 -Atqc "$goose_sql")"
if [[ "$source_goose" != "$restored_goose" ]]; then
  echo "restore drill: goose version mismatch" >&2
  printf '%s\n' "$source_goose" >"$work_dir/source-goose.txt"
  printf '%s\n' "$restored_goose" >"$work_dir/restored-goose.txt"
  diff -u "$work_dir/source-goose.txt" "$work_dir/restored-goose.txt" >&2 || true
  mismatches=$((mismatches + 1))
fi

if ((mismatches != 0)); then
  echo "restore drill: failed with $mismatches mismatch(es)" >&2
  exit 1
fi

max_goose_version="$(pg_url_exec SCRATCH psql -w -v ON_ERROR_STOP=1 -Atqc "SELECT max(version_id) FROM goose_db_version")"
printf 'restore drill: %s tables compared; row counts match\n' "$compared"
printf 'restore drill: goose versions match through %s\n' "$max_goose_version"
printf 'restore drill: ok\n'

#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$script_dir/pg-url.sh"
cd "$script_dir/.."

if [[ $# -ne 1 ]]; then
  echo "usage: DATABASE_URL=<database-url> scripts/backup.sh <output-dir>" >&2
  exit 2
fi
if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "backup: DATABASE_URL is required" >&2
  exit 2
fi
if ! command -v pg_dump >/dev/null 2>&1; then
  echo "backup: pg_dump is required" >&2
  exit 1
fi
if ! pg_url_parse DB "$DATABASE_URL"; then
  echo "backup: DATABASE_URL must be a postgres:// or postgresql:// URL" >&2
  exit 2
fi

output_dir="$1"
mkdir -p "$output_dir"

timestamp="$(date -u +%Y%m%dT%H%M%SZ)"
dump_file="$output_dir/cms-backup-$timestamp.dump"
if [[ -e "$dump_file" ]]; then
  echo "backup: $dump_file already exists" >&2
  exit 1
fi

# trash_restore_marker belongs to the database it is in, not to its backups:
# a restore must not drop or overwrite it (see scripts/restore.sh).
pg_url_exec DB pg_dump --format=custom --compress=6 --no-password --exclude-table=trash_restore_marker --file="$dump_file"

media_driver="${MEDIA_DRIVER:-local}"
if [[ -z "$media_driver" || "$media_driver" == "local" ]]; then
  media_note="$output_dir/cms-backup-$timestamp-media.txt"
  cat >"$media_note" <<EOF_NOTE
The database dump does not contain media files. MEDIA_DRIVER is local, so back up MEDIA_DIR (${MEDIA_DIR:-./data/media}) with the same retention schedule as this dump. In Docker Compose, local media lives in the media volume unless the deployment mounts another directory.
EOF_NOTE
  printf 'media note written to %s\n' "$media_note"
fi

printf 'backup written to %s\n' "$dump_file"

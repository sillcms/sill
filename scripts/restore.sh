#!/usr/bin/env bash
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$script_dir/pg-url.sh"

usage="usage: RESTORE_DATABASE_URL=<database-url> scripts/restore.sh [--force] [--keep-tokens | --exact] <dump-file>"
force=false
keep_tokens=false
exact=false
while (($#)); do
  case "$1" in
    --force)
      force=true
      shift
      ;;
    --keep-tokens)
      keep_tokens=true
      shift
      ;;
    # For a scratch database that is compared with its source, as
    # scripts/restore-drill.sh does: nobody is signed out. Row counts stay those
    # of the dump, but two steps of every restore still run: the trash starts its
    # days again and a backup listed as running is marked failed.
    --exact)
      exact=true
      shift
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "$usage" >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

if [[ $# -ne 1 ]]; then
  echo "$usage" >&2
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
sql_dir="$script_dir/../api/internal/backups"
for sql_file in sign_out.sql revoke_tokens.sql purge_site.sql publishing_off.sql; do
  if [[ ! -f "$sql_dir/$sql_file" ]]; then
    echo "restore: $sql_dir/$sql_file is missing; run the script from a full checkout" >&2
    exit 1
  fi
done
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

# Same key as serverMembershipLockKey in api/internal/backups/heartbeat.go:
# the API takes this advisory lock before joining server_heartbeats, so holding
# it blocks new API membership until this session ends.
server_membership_lock_key=$((0x636d735f737276))
membership_lock_classid=$((server_membership_lock_key >> 32))
membership_lock_objid=$((server_membership_lock_key & 4294967295))
membership_lock_dir=""
membership_lock_pid=""
membership_lock_fd_open=false
membership_lock_acquired=false
membership_lock_probe=0

release_membership_lock() {
  if [[ "$membership_lock_fd_open" == true ]]; then
    exec 3>&-
    membership_lock_fd_open=false
  fi
  if [[ -n "$membership_lock_pid" ]]; then
    # The holder's session has no writes to lose, so killing it is a safe unlock.
    kill -KILL "$membership_lock_pid" 2>/dev/null || true
    wait "$membership_lock_pid" 2>/dev/null || true
  fi
  if [[ -n "$membership_lock_dir" ]]; then
    rm -f "$membership_lock_dir/input" "$membership_lock_dir/psql.log" "$membership_lock_dir/pg_restore.log"
    rmdir "$membership_lock_dir" 2>/dev/null || true
  fi
}

take_membership_lock() {
  membership_lock_dir="$(mktemp -d "${TMPDIR:-/tmp}/restore-membership.XXXXXX")"
  local fifo="$membership_lock_dir/input"
  mkfifo "$fifo"
  exec 3<>"$fifo"
  membership_lock_fd_open=true

  pg_url_export TARGET
  local tag="sill-restore-$$"
  PGAPPNAME="$tag" psql -w --no-psqlrc -qAt 3<&- <"$fifo" >"$membership_lock_dir/psql.log" 2>&1 &
  membership_lock_pid=$!
  printf 'SET idle_session_timeout = 0;\n' >&3
  printf 'SELECT pg_advisory_lock(%d);\n' "$server_membership_lock_key" >&3

  local sql="SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid WHERE l.locktype = 'advisory' AND l.classid = $membership_lock_classid::oid AND l.objid = $membership_lock_objid::oid AND l.granted AND a.application_name = :'lock_tag'"
  local locked=""
  for ((i = 0; i < 100; i++)); do
    if locked="$(printf '%s\n' "$sql" | pg_url_exec TARGET psql -w -v ON_ERROR_STOP=1 -Atq -v lock_tag="$tag" 2>/dev/null)" && [[ "$locked" == "1" ]]; then
      membership_lock_acquired=true
      return 0
    fi
    sleep 0.1
  done
  echo "restore: timed out waiting for the API membership lock; another backup or restore may still be running" >&2
  return 1
}

membership_lock_still_held() {
  if [[ "$membership_lock_acquired" != true || -z "$membership_lock_pid" ]]; then
    return 1
  fi
  if ! kill -0 "$membership_lock_pid" 2>/dev/null; then
    return 1
  fi

  membership_lock_probe=$((membership_lock_probe + 1))
  local marker="restore-lock-probe-$membership_lock_probe"
  if ! printf "SELECT concat('%s:', count(*)) FROM pg_locks WHERE locktype = 'advisory' AND classid = %d::oid AND objid = %d::oid AND pid = pg_backend_pid() AND granted;\n" \
    "$marker" "$membership_lock_classid" "$membership_lock_objid" 2>/dev/null >&3; then
    return 2
  fi

  for ((i = 0; i < 40; i++)); do
    if [[ -f "$membership_lock_dir/psql.log" ]]; then
      if grep -q "^${marker}:1$" "$membership_lock_dir/psql.log"; then
        return 0
      fi
      if grep -q "^${marker}:0$" "$membership_lock_dir/psql.log"; then
        return 1
      fi
    fi
    if ! kill -0 "$membership_lock_pid" 2>/dev/null; then
      return 1
    fi
    sleep 0.05
  done
  return 2
}

fail_restore_lock() {
  local state="$1"
  rm -f "$list_file"
  if ((state == 1)); then
    echo "restore: the API membership lock was lost during the restore; writes made during the restore may be missing, and sign-ins and tokens from the dump may still work; stop the API and run the script again with --force" >&2
  else
    echo "restore: could not confirm the API membership lock during the restore; writes made during the restore may be missing, and sign-ins and tokens from the dump may still work; stop the API and run the script again with --force" >&2
  fi
  exit 1
}

# PostgreSQL quotes table rows after these labels, and a row can hold a password
# hash. A value can contain line breaks and labels, so nothing after the first
# one is safe to print.
print_without_rows() {
  awk '
    /^(DETAIL|CONTEXT|LINE [0-9]+|Command was: INSERT)/ {
      print "restore: the rest of this error is left out because it can quote table rows; the log of the PostgreSQL server has it"
      exit
    }
    { print }
  ' "$1" >&2
}

trap release_membership_lock EXIT
take_membership_lock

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
restore_lock_state=0
if membership_lock_still_held; then
  lock_state=0
else
  lock_state=$?
fi
if ((lock_state != 0)); then
  fail_restore_lock "$lock_state"
fi
(
  pg_url_export TARGET
  # print_without_rows looks for labels in English.
  export LC_ALL=C
  exec pg_restore -w --dbname "$TARGET_DATABASE" --clean --if-exists --exit-on-error --single-transaction --no-owner --no-privileges --use-list="$list_file" "$dump_file"
) 2>"$membership_lock_dir/pg_restore.log" &
pg_restore_pid=$!
lock_probe_delay=10
while kill -0 "$pg_restore_pid" 2>/dev/null; do
  if ((lock_probe_delay == 0)); then
    if membership_lock_still_held; then
      lock_state=0
    else
      lock_state=$?
    fi
    if ((lock_state != 0)); then
      restore_lock_state="$lock_state"
      kill "$pg_restore_pid" 2>/dev/null || true
      break
    fi
    lock_probe_delay=10
  else
    lock_probe_delay=$((lock_probe_delay - 1))
  fi
  sleep 0.1
done
pg_restore_status=0
wait "$pg_restore_pid" 2>/dev/null || pg_restore_status=$?
print_without_rows "$membership_lock_dir/pg_restore.log"
if ((restore_lock_state != 0)); then
  fail_restore_lock "$restore_lock_state"
fi
if ((pg_restore_status != 0)); then
  rm -f "$list_file"
  exit 1
fi
rm -f "$list_file"

# The dump of a backup from the admin still names that backup as running, and a
# server that finds one deletes its file after BACKUP_RETENTION.
finish_args=(
  -c "DO \$\$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_attribute
    WHERE attrelid = to_regclass('entries') AND attname = 'trashed_at' AND NOT attisdropped) THEN
    UPDATE entries SET trashed_at = now() WHERE status = 'trash';
  END IF;
  IF to_regclass('backups') IS NOT NULL THEN
    UPDATE backups SET status = 'failed', error = 'the backup stopped before it finished', finished_at = now()
      WHERE status = 'running';
  END IF;
END
\$\$"
  -c "DELETE FROM trash_restore_marker"
)
if [[ "$exact" != true ]]; then
  finish_args+=(-f "$sql_dir/sign_out.sql" -f "$sql_dir/purge_site.sql"
    -f "$sql_dir/publishing_off.sql" -c "SELECT pg_temp.publishing_off()")
  if [[ "$keep_tokens" != true ]]; then
    finish_args+=(-f "$sql_dir/revoke_tokens.sql" -c "SELECT pg_temp.revoke_tokens()")
  fi
fi
# Terse errors quote no rows.
if ! pg_url_exec TARGET psql -w --no-psqlrc -q -v ON_ERROR_STOP=1 -v VERBOSITY=terse --single-transaction "${finish_args[@]}" >/dev/null; then
  echo "restore: the database was restored, but its last steps failed: sign-ins and tokens from the dump may still work; run the script again with --force before you start the API" >&2
  exit 1
fi
if membership_lock_still_held; then
  lock_state=0
else
  lock_state=$?
fi
if ((lock_state != 0)); then
  fail_restore_lock "$lock_state"
fi
if [[ "$exact" == true ]]; then
  echo "restore: --exact kept every sign-in and token in the dump, started the days of the trash again and marked a backup listed as running failed; do not start the API on this database"
elif [[ "$keep_tokens" == true ]]; then
  echo "restore: signed everyone out; --keep-tokens kept the API tokens, app grants, invitations and share links in the dump, including any that were revoked after it was taken"
else
  echo "restore: signed everyone out and revoked every API token, app grant, invitation and share link in the dump"
fi
if [[ "$exact" != true ]]; then
  echo "restore: publishing to a connected host is off until an administrator turns it on again under Publishing"
  cat <<'CHECKS'
restore: the accounts are the ones in the dump. Start the API with MAIL_DRIVER, OIDC_ISSUER_URL, OIDC_PROVIDERS, GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET empty until you have checked the email addresses, because password resets go to them. Check what changed after the dump was taken, because the script cannot know it:
  - email addresses that were changed: the old address is back. Check it before you turn email on
  - accounts that were deactivated or deleted: deactivate them again
  - roles that were lowered and publishing rights that were withdrawn: change them again
  - passkeys, single sign-on links and two-step methods that were removed or replaced: they work again
  - passwords that were changed: the old ones work again
  - settings that limit access: the Security page, required approval and the webhooks are the ones in the dump
CHECKS
fi
printf 'restore complete\n'

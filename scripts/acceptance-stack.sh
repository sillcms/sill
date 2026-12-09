#!/usr/bin/env bash
# usage: scripts/acceptance-stack.sh up|down <run-id>; manage one disposable UX acceptance stack
set -euo pipefail

usage() {
  echo "usage: scripts/acceptance-stack.sh up|down <run-id>" >&2
}

if [ "$#" -ne 2 ]; then
  usage
  exit 2
fi

action="$1"
run_id="$2"
case "$action" in
  up|down) ;;
  *)
    usage
    exit 2
    ;;
esac
case "$run_id" in
  ""|*[!a-z0-9-]*|-*|*-)
    usage
    exit 2
    ;;
esac
if [ "${#run_id}" -gt 40 ]; then
  usage
  exit 2
fi

cd "$(dirname "$0")/.."
project="ux-$run_id"
run_dir="acceptance/runs/$run_id"

compose() {
  docker compose -p "$project" --profile app "$@"
}

if [ "$action" = down ]; then
  mkdir -p "$run_dir"
  if [ -f "$run_dir/admin.pid" ]; then
    pid=$(cat "$run_dir/admin.pid")
    case "$pid" in
      ""|*[!0-9]*)
        pid=""
        ;;
    esac
    if [ -n "$pid" ]; then
      command_line=$(ps -p "$pid" -o command= 2>/dev/null || true)
      case "$command_line" in
        *"bun run dev"*|*vite*)
          kill "$pid" 2>/dev/null || true
          ;;
      esac
    fi
    rm -f "$run_dir/admin.pid"
  fi
  if ! compose down -v >"$run_dir/compose-down.log" 2>&1; then
    echo "acceptance-stack: down failed for $project; log=$run_dir/compose-down.log" >&2
    exit 1
  fi
  echo "acceptance-stack: down project=$project"
  exit 0
fi

if [ -f "$run_dir/run.json" ]; then
  echo "acceptance-stack: run already exists: $run_id" >&2
  exit 1
fi
for command_name in docker curl bun; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    echo "acceptance-stack: missing command: $command_name" >&2
    exit 1
  fi
done
mkdir -p "$run_dir"

if ! ports_output=$(bun -e 'const servers=[]; for (let i=0;i<5;i++) servers.push(Bun.serve({hostname:"127.0.0.1",port:0,fetch(){return new Response("ok")}})); console.log(servers.map(s=>s.port).join(" ")); for (const s of servers) s.stop(true)'); then
  echo "acceptance-stack: could not allocate local ports" >&2
  exit 1
fi
# shellcheck disable=SC2086
set -- $ports_output
if [ "$#" -ne 5 ]; then
  echo "acceptance-stack: could not allocate five local ports" >&2
  exit 1
fi
postgres_port="$1"
api_port="$2"
site_port="$3"
web_port="$4"
admin_port="$5"
for port in "$postgres_port" "$api_port" "$site_port" "$web_port" "$admin_port"; do
  case "$port" in
    ""|*[!0-9]*)
      echo "acceptance-stack: could not allocate local ports" >&2
      exit 1
      ;;
  esac
done

if ! (
  cd admin
  bun install --frozen-lockfile
) >"$run_dir/admin-install.log" 2>&1; then
  echo "acceptance-stack: admin dependency install failed; log=$run_dir/admin-install.log" >&2
  exit 1
fi

db_safe=$(printf '%s' "$run_id" | tr '-' '_')
db_name="ux_$db_safe"
export POSTGRES_PASSWORD="${POSTGRES_PASSWORD:-cms}"
export POSTGRES_DB="$db_name"
export POSTGRES_HOST_PORT="$postgres_port"
export API_HOST_PORT="$api_port"
export SITE_HOST_PORT="$site_port"
export WEB_HOST_PORT="$web_port"
export APP_ENV=development
export SITE_URL="http://127.0.0.1:$site_port"

api_url="http://127.0.0.1:$api_port"
site_url="http://127.0.0.1:$site_port"
renderer_url="http://127.0.0.1:$web_port"
admin_url="http://127.0.0.1:$admin_port"
start_url="$admin_url/login"
database_url="postgres://cms:$POSTGRES_PASSWORD@127.0.0.1:$postgres_port/$db_name?sslmode=disable"

if ! compose up -d --build >"$run_dir/compose-up.log" 2>&1; then
  echo "acceptance-stack: compose up failed for $project; log=$run_dir/compose-up.log" >&2
  exit 1
fi

tries=0
while [ "$tries" -lt 90 ]; do
  if curl -fsS "$api_url/readyz" >/dev/null 2>&1; then
    break
  fi
  tries=$((tries + 1))
  sleep 1
done
if [ "$tries" -eq 90 ]; then
  echo "acceptance-stack: API did not become ready at $api_url/readyz" >&2
  exit 1
fi

(
  cd admin || exit 1
  export CMS_API_URL="$api_url"
  exec bun run dev --host 127.0.0.1 --port "$admin_port" --strictPort
) >"$run_dir/admin.log" 2>&1 &
admin_pid=$!
printf '%s\n' "$admin_pid" >"$run_dir/admin.pid"

tries=0
while [ "$tries" -lt 45 ]; do
  if curl -fsS "$start_url" >/dev/null 2>&1; then
    break
  fi
  if ! kill -0 "$admin_pid" 2>/dev/null; then
    break
  fi
  tries=$((tries + 1))
  sleep 1
done
if [ "$tries" -eq 45 ] || ! kill -0 "$admin_pid" 2>/dev/null; then
  echo "acceptance-stack: admin did not become ready at $start_url; log=$run_dir/admin.log" >&2
  exit 1
fi

json_tmp="$run_dir/run.json.tmp"
cat >"$json_tmp" <<EOF_JSON
{
  "run_id": "$run_id",
  "project": "$project",
  "created_at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "api_url": "$api_url",
  "site_url": "$site_url",
  "renderer_url": "$renderer_url",
  "admin_url": "$admin_url",
  "start_url": "$start_url",
  "database": {
    "host": "127.0.0.1",
    "port": $postgres_port,
    "name": "$db_name",
    "user": "cms"
  },
  "database_url": "$database_url"
}
EOF_JSON
chmod 600 "$json_tmp"
mv "$json_tmp" "$run_dir/run.json"
echo "acceptance-stack: start-url=$start_url"

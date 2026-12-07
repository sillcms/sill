#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
base_url="http://localhost:8080"
content_path=""
gate=false
positional=0

while (($#)); do
  case "$1" in
    --gate)
      gate=true
      shift
      ;;
    *)
      if ((positional == 0)); then
        base_url="${1%/}"
        positional=1
      elif [[ -z "$content_path" ]]; then
        content_path="$1"
      else
        echo "usage: scripts/agent-readiness.sh [base-url] [content-path] [--gate]" >&2
        exit 2
      fi
      shift
      ;;
  esac
done

if [[ -z "$content_path" ]]; then
  api_url="${CMS_API_URL:-$base_url}"
  if [[ -z "${CMS_API_URL:-}" && "$base_url" == "http://localhost:8080" ]]; then
    api_url="http://localhost:8795"
  fi
  public_token="${CMS_PUBLIC_TOKEN:-${PUBLIC_TOKEN:-change-me-public}}"
  content_path="$(CMS_API_URL="$api_url" CMS_PUBLIC_TOKEN="$public_token" bun "$root_dir/scripts/agent-readiness-path.ts")"
fi

[[ "$content_path" == /* ]] || content_path="/$content_path"

mkdir -p "$root_dir/docs/agent-readiness"
cd "$root_dir"
npx --yes agent-readiness-cli@0.4.0 "$base_url" \
  --preset content \
  --include-llms-txt \
  --include-agents-md \
  --content-url "${base_url}${content_path}" \
  --format json > docs/agent-readiness/latest.json
npx --yes agent-readiness-cli@0.4.0 "$base_url" \
  --preset content \
  --include-llms-txt \
  --include-agents-md \
  --content-url "${base_url}${content_path}" \
  --format md > docs/agent-readiness/latest.md

bun scripts/agent-readiness-gate.ts score docs/agent-readiness/latest.json
if $gate; then
  bun scripts/agent-readiness-gate.ts gate docs/agent-readiness/baseline.json docs/agent-readiness/latest.json
fi

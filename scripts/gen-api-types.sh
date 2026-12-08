#!/usr/bin/env bash
# Generates web/src/lib/api/*-schema.ts from api/openapi/*.json.
# With --check, fails when the committed files differ from fresh output.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
out="$root/web/src/lib/api"
dest=$out
if [ "${1:-}" = "--check" ]; then
  dest=$(mktemp -d)
  trap 'rm -rf "$dest"' EXIT
fi
cd "$root/web"
for name in admin public; do
  bunx --no-install openapi-typescript "$root/api/openapi/$name.json" -o "$dest/$name-schema.ts" --silent
done
if [ "$dest" != "$out" ]; then
  for name in admin public; do
    if ! diff -u "$out/$name-schema.ts" "$dest/$name-schema.ts"; then
      echo "web/src/lib/api/$name-schema.ts is stale: run scripts/gen-api-types.sh"
      exit 1
    fi
  done
fi

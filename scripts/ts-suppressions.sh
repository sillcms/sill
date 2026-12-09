#!/usr/bin/env bash
# usage: scripts/ts-suppressions.sh; fail on TypeScript error suppressions outside the allowed places
set -euo pipefail
cd "$(dirname "$0")/.."
# Allowed: @ts-expect-error in a test that proves a call must not type-check, @ts-nocheck in generated files.
found=$(git grep -nE '@ts-(ignore|expect-error|nocheck)' -- 'web/src' 'admin/src' 'scripts' ':!scripts/ts-suppressions.sh' ':!scripts/ts-suppressions.test.ts' \
  | awk -F: '
      $0 ~ /@ts-ignore/ { print; next }
      $0 ~ /@ts-expect-error/ && $1 !~ /\.test\.tsx?$/ { print; next }
      $0 ~ /@ts-nocheck/ && $1 !~ /\.gen\.ts$/ { print }
    ' || true)
if [ -n "$found" ]; then
  echo "ts-suppressions: fix the type instead of suppressing the error:" >&2
  echo "$found" >&2
  exit 1
fi

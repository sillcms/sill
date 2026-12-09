#!/usr/bin/env bash
# usage: scripts/ts-suppressions.sh; fail on TypeScript error suppressions outside the allowed places
set -euo pipefail
cd "$(dirname "$0")/.."

paths=('web' 'admin' 'scripts' ':!scripts/ts-suppressions.sh' ':!scripts/ts-suppressions.test.ts')
bad=()
# NUL-separated names, so a file name containing ":" cannot pass for an allowed one.
while IFS= read -r -d '' f; do bad+=("$f: @ts-ignore"); done < <(git grep -lz '@ts-ignore' -- "${paths[@]}" || true)
# Allowed: @ts-expect-error in a test that proves a call must not type-check, @ts-nocheck in generated files.
while IFS= read -r -d '' f; do
  case "$f" in *.test.ts | *.test.tsx) ;; *) bad+=("$f: @ts-expect-error") ;; esac
done < <(git grep -lz '@ts-expect-error' -- "${paths[@]}" || true)
while IFS= read -r -d '' f; do
  case "$f" in *.gen.ts) ;; *) bad+=("$f: @ts-nocheck") ;; esac
done < <(git grep -lz '@ts-nocheck' -- "${paths[@]}" || true)

if [ "${#bad[@]}" -gt 0 ]; then
  echo "ts-suppressions: fix the type instead of suppressing the error:" >&2
  printf '%s\n' "${bad[@]}" >&2
  exit 1
fi

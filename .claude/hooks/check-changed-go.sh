#!/usr/bin/env bash
# Blocks the end of a turn or task while uncommitted Go changes fail go vet or
# go test. Exit 2 is what blocks; exit 1 would let the turn finish.
set -euo pipefail

input=$(cat)
[ "$(printf '%s' "$input" | jq -r '.stop_hook_active // false')" = "true" ] && exit 0

cd "$(git rev-parse --show-toplevel)"
changed=$( { git diff --name-only HEAD -- 'api/*.go'; git ls-files --others --exclude-standard -- 'api/*.go'; } | sort -u)
[ -n "$changed" ] || exit 0

pkgs=$(printf '%s\n' "$changed" | while read -r f; do [ -f "$f" ] && dirname "${f#api/}"; done | sort -u | sed 's|^|./|')
[ -n "$pkgs" ] || exit 0

cd api
# shellcheck disable=SC2086
if ! out=$(go vet -p 1 $pkgs 2>&1 && go test -p 1 $pkgs 2>&1); then
  printf 'Uncommitted Go changes fail go vet or go test:\n%s\n' "$(printf '%s\n' "$out" | tail -40)" >&2
  exit 2
fi

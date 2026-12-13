#!/usr/bin/env bash
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

git diff --check
git diff --cached --check

unmerged=$(git diff --name-only --diff-filter=U)
if [ -n "$unmerged" ]; then
  printf 'unmerged files remain:\n%s\n' "$unmerged" >&2
  exit 1
fi

markers=$(git grep -n -E '^(<{7}|[|]{7}|={7}|>{7})( |$)' -- . || true)
if [ -n "$markers" ]; then
  printf 'conflict markers remain:\n%s\n' "$markers" >&2
  exit 1
fi

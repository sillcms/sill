#!/usr/bin/env bash
# usage: scripts/land.sh; merge origin/main, then validate the resolution and run the repository check
set -euo pipefail

usage() {
  echo "usage: scripts/land.sh" >&2
}

if [ "$#" -ne 0 ]; then
  usage
  exit 2
fi

cd "$(dirname "$0")/.."

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "land: not inside a git worktree" >&2
  exit 1
fi

print_conflicts() {
  local files="$1" dir file group
  dir=$(mktemp -d "${TMPDIR:-/tmp}/land-conflicts.XXXXXX")
  printf '%s\n' "$files" | while IFS= read -r file; do
    [ -n "$file" ] || continue
    case "$file" in
      api/internal/testdb/testdb.go)
        group="testdb TRUNCATE list"
        ;;
      api/internal/httpapi/httpapi.go)
        group="httpapi routes and deps"
        ;;
      api/internal/httpapi/problem.go)
        group="errorHandler cases"
        ;;
      api/internal/auth/*)
        group="auth capabilities"
        ;;
      README.md|docs/reference/api.md)
        group="route documentation rows"
        ;;
      api/internal/db/migrations/*)
        group="migrations"
        ;;
      api/internal/content/*.go)
        group="content package helpers"
        ;;
      *)
        group="other files"
        ;;
    esac
    printf '%s\n' "$file" >>"$dir/$group"
  done

  echo "conflicted files by landing rule:"
  for group in \
    "testdb TRUNCATE list" \
    "httpapi routes and deps" \
    "errorHandler cases" \
    "auth capabilities" \
    "route documentation rows" \
    "migrations" \
    "content package helpers" \
    "other files"; do
    if [ -f "$dir/$group" ]; then
      printf '  %s:\n' "$group"
      sed 's/^/    /' "$dir/$group"
    fi
  done
  rm -rf "$dir"
}

merge_in_progress=false
if git rev-parse -q --verify MERGE_HEAD >/dev/null 2>&1; then
  merge_in_progress=true
else
  if ! git fetch -q origin; then
    echo "land: git fetch origin failed" >&2
    exit 1
  fi
  merge_log=$(mktemp "${TMPDIR:-/tmp}/land-merge.XXXXXX")
  if ! git merge -q --no-edit origin/main >"$merge_log" 2>&1; then
    unmerged=$(git diff --name-only --diff-filter=U)
    if [ -n "$unmerged" ]; then
      print_conflicts "$unmerged"
      count=$(printf '%s\n' "$unmerged" | sed '/^$/d' | wc -l | tr -d ' ')
      echo "land: conflicts in $count files; merge-log=$merge_log"
      exit 1
    fi
    cat "$merge_log" >&2
    echo "land: git merge origin/main failed; merge-log=$merge_log" >&2
    exit 1
  fi
  rm -f "$merge_log"
fi

unmerged=$(git diff --name-only --diff-filter=U)
if [ -n "$unmerged" ]; then
  print_conflicts "$unmerged"
  count=$(printf '%s\n' "$unmerged" | sed '/^$/d' | wc -l | tr -d ' ')
  echo "land: conflicts in $count files"
  exit 1
fi

resolution_log=$(mktemp "${TMPDIR:-/tmp}/land-resolution.XXXXXX")
if ! skills/landing-branches/scripts/check-merge-resolution.sh >"$resolution_log" 2>&1; then
  cat "$resolution_log" >&2
  echo "land: merge resolution is not clean; resolution-log=$resolution_log" >&2
  exit 1
fi
rm -f "$resolution_log"

check_log=$(mktemp "${TMPDIR:-/tmp}/land-check.XXXXXX")
rc=0
if scripts/check.sh >"$check_log" 2>&1; then
  state=merged
  if [ "$merge_in_progress" = true ]; then
    state=resolution-ready
  fi
  printf 'land: check ok head=%s ahead=%s state=%s\n' \
    "$(git rev-parse --short HEAD)" \
    "$(git rev-list --count origin/main..HEAD)" \
    "$state"
  exit 0
else
  rc=$?
fi

failures=$(grep -E '^(--- FAIL|FAIL|gofmt needed|error:|Error:)' "$check_log" 2>/dev/null | head -3 | tr '\n' ' ' || true)
printf 'land: check failed rc=%s log=%s failures=[%s]\n' "$rc" "$check_log" "$failures" >&2
exit 1

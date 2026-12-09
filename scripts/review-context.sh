#!/usr/bin/env bash
# usage: scripts/review-context.sh <base> <head>; print review context for the merge diff
set -euo pipefail

usage() {
  echo "usage: scripts/review-context.sh <base> <head>" >&2
}

if [ "$#" -ne 2 ]; then
  usage
  exit 2
fi

base="$1"
head="$2"
cd "$(dirname "$0")/.."

if ! git rev-parse --verify "$base^{commit}" >/dev/null 2>&1; then
  echo "review-context: unknown base commit: $base" >&2
  exit 1
fi
if ! git rev-parse --verify "$head^{commit}" >/dev/null 2>&1; then
  echo "review-context: unknown head commit: $head" >&2
  exit 1
fi

range="$base...$head"
if ! diff_stat=$(git diff --stat "$range" 2>/dev/null); then
  echo "review-context: cannot diff $range" >&2
  exit 1
fi
if [ -z "$diff_stat" ]; then
  echo "review-context: no changes in $range" >&2
  exit 1
fi
files=$(git diff --name-only --diff-filter=ACMRDT "$range")

subject=$(git log -1 --format=%s "$head")
issue=$(printf '%s\n' "$subject" | grep -o '(#[0-9][0-9]*)' | head -1 | tr -d '(#)' || true)
if [ -z "$issue" ]; then
  issue=none
else
  issue="#$issue"
fi

routes_golden=no
guards_golden=no
groups_dir=$(mktemp -d "${TMPDIR:-/tmp}/review-context.XXXXXX")
printf '%s\n' "$files" | while IFS= read -r file; do
  [ -n "$file" ] || continue
  case "$file" in
    api/internal/db/migrations/*)
      group="migrations"
      ;;
    api/*)
      group="Go"
      ;;
    web/*)
      group="web"
      ;;
    admin/*)
      group="admin"
      ;;
    docs/*|skills/*|*.md)
      group="docs"
      ;;
    *)
      group="other"
      ;;
  esac
  printf '%s\n' "$file" >>"$groups_dir/$group"
done

case "$files" in
  *api/internal/httpapi/testdata/routes.golden*)
    routes_golden=yes
    ;;
esac
case "$files" in
  *api/internal/httpapi/testdata/route_guards.golden*)
    guards_golden=yes
    ;;
esac

printf 'review context: %s\n' "$range"
printf 'linked issue: %s\n' "$issue"
echo "diff stat:"
printf '%s\n' "$diff_stat"
echo "changed files:"
for group in Go migrations web admin docs other; do
  if [ -f "$groups_dir/$group" ]; then
    printf '  %s:\n' "$group"
    sed 's/^/    /' "$groups_dir/$group"
  fi
done
printf 'routes golden changed: %s\n' "$routes_golden"
printf 'route guards golden changed: %s\n' "$guards_golden"
rm -rf "$groups_dir"

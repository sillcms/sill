#!/usr/bin/env bash
# Renders a brief from skills/writing-briefs/templates, fills the issue and pull request slots from gh,
# and refuses to print a brief with an unfilled or empty slot, a stray #N, a closed issue or a pull
# request title that does not end with the issue number.
set -euo pipefail
shopt -u patsub_replacement 2>/dev/null || true

usage() {
  echo "usage: brief.sh <build|fix-round|re-review|merge-request> --issue N [--pr N] [--set KEY=VALUE] [--file KEY=PATH] [--allow-ref N] ..." >&2
  exit 2
}
refuse() {
  echo "brief: refused: $*" >&2
  exit 1
}

[ $# -ge 1 ] || usage
tpl="$(cd "$(dirname "$0")/.." && pwd)/templates/$1.md"
shift
[ -f "$tpl" ] || usage

issue=""
pr=""
allowed=""
user_keys=()
user_vals=()
while [ $# -gt 0 ]; do
  [ $# -ge 2 ] || usage
  case "$1" in
    --issue) issue=$2 ;;
    --pr) pr=$2 ;;
    --set | --file)
      [[ $2 == [A-Z]*=* ]] || usage
      user_keys+=("${2%%=*}")
      if [ "$1" = --set ]; then user_vals+=("${2#*=}"); else user_vals+=("$(cat "${2#*=}")"); fi
      ;;
    --allow-ref) allowed="$allowed $2" ;;
    *) usage ;;
  esac
  shift 2
done
[[ $issue =~ ^[0-9]+$ ]] || usage
[[ -z $pr || $pr =~ ^[0-9]+$ ]] || usage

state=$(gh issue view "$issue" --json state --jq .state)
[ "$state" = OPEN ] || refuse "issue #$issue is $state"
keys=(ISSUE ISSUE_TITLE ACCEPTANCE_CHECKS RENDERED_AT)
vals=("$issue" "$(gh issue view "$issue" --json title --jq .title)")
# The acceptance checks are the lines under the issue's "## Acceptance checks" heading, up to the next heading.
vals+=("$(gh issue view "$issue" --json body --jq .body | tr -d '\r' | awk '/^## /{f=0} f; /^## Acceptance checks/{f=1}' | sed '/./,$!d')")
vals+=("$(date -u +%Y-%m-%dT%H:%MZ)")

if [ -n "$pr" ]; then
  title=$(gh pr view "$pr" --json title --jq .title)
  title_re="\((#[0-9]+, )*#$issue\)\$"
  [[ $title =~ $title_re ]] || refuse "PR #$pr title does not end with (#$issue): $title"
  keys+=(PR HEAD_SHA BRANCH)
  vals+=("$pr" "$(gh pr view "$pr" --json headRefOid --jq .headRefOid)" "$(gh pr view "$pr" --json headRefName --jq .headRefName)")
fi
# Values from gh come first, so a --set cannot replace the issue or pull request facts.
keys+=(${user_keys[@]+"${user_keys[@]}"})
vals+=(${user_vals[@]+"${user_vals[@]}"})

text=$(cat "$tpl")
for i in "${!keys[@]}"; do
  slot="{{${keys[$i]}}}"
  [[ $text != *"$slot"* ]] && continue
  [ -n "${vals[$i]}" ] || refuse "$slot is empty; give a value, or skip: <reason>"
  text=${text//"$slot"/${vals[$i]}}
done

left=$(printf '%s\n' "$text" | grep -oE '\{\{[^}]*\}\}' | sort -u | tr '\n' ' ' || true)
[ -z "$left" ] || refuse "unfilled slots: $left"

stray=""
for ref in $(printf '%s\n' "$text" | grep -oE '#[0-9]+' | sort -u || true); do
  case " $issue $pr $allowed " in
    *" ${ref#\#} "*) ;;
    *) stray="$stray $ref" ;;
  esac
done
[ -z "$stray" ] || refuse "references other than #$issue${pr:+ and #$pr}:$stray (pass --allow-ref N if one is meant)"

printf '%s\n' "$text"
if command -v sha256sum >/dev/null; then sum=sha256sum; else sum="shasum -a 256"; fi
echo "brief sha256: $(printf '%s\n' "$text" | $sum | cut -d' ' -f1)" >&2

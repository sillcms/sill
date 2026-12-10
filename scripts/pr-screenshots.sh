#!/usr/bin/env bash
# usage: scripts/pr-screenshots.sh [--dry-run] <pr-number> <list-file>
# Capture each listed page at desktop and mobile size, commit the PNGs to the pr-screenshots branch
# under pr-<number>/ and print Markdown tables for the pull request body.
#
# Each line of the list file is "<name> <public|admin> <url> <alt text>"; # starts a comment.
#   home        public  http://localhost:8080/           Home page with the latest posts
#   admin-login public  http://localhost:5173/login      Admin sign-in form
#   entries     admin   http://localhost:5173/entries    Entries list signed in as an administrator
# "admin" pages are captured signed in. Set SCREENSHOT_EMAIL and SCREENSHOT_PASSWORD, or leave them
# unset against a local admin and the script creates screenshots@example.com with the cms CLI
# (using DATABASE_URL or .env) and gives it a fresh random password.
# --dry-run captures without committing or pushing; the image folder is printed either way.
set -euo pipefail

playwright=playwright@1.65.0
repo=sillcms/sill
branch="pr-screenshots"

usage() {
  echo "usage: scripts/pr-screenshots.sh [--dry-run] <pr-number> <list-file>" >&2
  exit 2
}

dry_run=false
if [ "${1:-}" = --dry-run ]; then
  dry_run=true
  shift
fi
[ "$#" -eq 2 ] || usage
pr="$1"
list="$2"
case "$pr" in "" | *[!0-9]*) usage ;; esac
[ -f "$list" ] || usage

root="$(cd "$(dirname "$0")/.." && pwd)"
out="$(mktemp -d)"
trap 'rm -f "$out/session.json" "$out/cookies.txt"' EXIT

admin_origin=""
while read -r name kind url _; do
  case "$name" in "" | \#*) continue ;; esac
  case "$name" in *[!a-z0-9-]*) echo "pr-screenshots: name must be lowercase letters, digits and dashes: $name" >&2; exit 2 ;; esac
  case "$kind" in public | admin) ;; *) echo "pr-screenshots: kind must be public or admin: $name" >&2; exit 2 ;; esac
  if [ "$kind" = admin ] && [ -z "$admin_origin" ]; then
    admin_origin="$(printf '%s' "$url" | sed -E 's#^(https?://[^/]+).*#\1#')"
  fi
done <"$list"

sign_in() {
  local email="${SCREENSHOT_EMAIL:-}" password="${SCREENSHOT_PASSWORD:-}" host token
  if [ -z "$email" ] || [ -z "$password" ]; then
    host="$(printf '%s' "$admin_origin" | sed -E 's#^https?://([^:/]+).*#\1#')"
    case "$host" in
      localhost | 127.0.0.1) ;;
      *) echo "pr-screenshots: set SCREENSHOT_EMAIL and SCREENSHOT_PASSWORD for $admin_origin" >&2; exit 1 ;;
    esac
    email=screenshots@example.com
    password="$(openssl rand -hex 16)"
    (cd "$root/api" && go run ./cmd/cms user create --email "$email" --name "Screenshots" --role administrator >/dev/null 2>&1) || true
    token="$(cd "$root/api" && go run ./cmd/cms user reset-link --admin-url "$admin_origin" "$email" | sed -n 's/.*#token=//p')"
    [ -n "$token" ] || { echo "pr-screenshots: could not create a reset link for $email" >&2; exit 1; }
    jq -n --arg t "$token" --arg p "$password" '{token: $t, password: $p}' |
      curl -fsS -o /dev/null -H 'Content-Type: application/json' -H 'X-CMS-CSRF: 1' --data @- "$admin_origin/api/v1/admin/password-reset"
  fi
  jq -n --arg e "$email" --arg p "$password" '{email: $e, password: $p}' |
    curl -fsS -o /dev/null -c "$out/cookies.txt" -H 'Content-Type: application/json' -H 'X-CMS-CSRF: 1' --data @- "$admin_origin/api/v1/admin/session"
  host="$(printf '%s' "$admin_origin" | sed -E 's#^https?://([^:/]+).*#\1#')"
  awk '$6 == "cms_session" { print $7 }' "$out/cookies.txt" |
    jq -R --arg host "$host" \
      '{cookies: [{name: "cms_session", value: ., domain: $host, path: "/", expires: -1, httpOnly: true, secure: false, sameSite: "Lax"}], origins: []}' \
      >"$out/session.json"
  [ -s "$out/session.json" ] || { echo "pr-screenshots: sign-in to $admin_origin failed" >&2; exit 1; }
}

[ -z "$admin_origin" ] || sign_in
bunx "$playwright" install chromium >/dev/null

tables=""
while read -r name kind url alt; do
  case "$name" in "" | \#*) continue ;; esac
  storage=()
  [ "$kind" = admin ] && storage=(--load-storage "$out/session.json")
  for size in desktop:1440,900 mobile:390,844; do
    bunx "$playwright" screenshot ${storage[@]+"${storage[@]}"} --viewport-size "${size#*:}" --full-page --wait-for-timeout 1500 \
      "$url" "$out/$name-${size%%:*}.png" </dev/null >/dev/null
  done
  alt="${alt:-$name}"
  alt="${alt//\"/&quot;}"
  base="https://raw.githubusercontent.com/$repo/$branch/pr-$pr/$name"
  tables+="**$alt**

| Desktop (1440×900) | Mobile (390×844) |
| --- | --- |
| <img src=\"$base-desktop.png\" alt=\"$alt, desktop\" width=\"480\"> | <img src=\"$base-mobile.png\" alt=\"$alt, mobile\" width=\"200\"> |

"
done <"$list"

echo "pr-screenshots: images in $out" >&2
if [ "$dry_run" = true ]; then
  exit 0
fi

# Build the commit with a private index so the working tree and current branch stay untouched.
cd "$root"
export GIT_INDEX_FILE="$out/index"
parent=()
if git fetch -q origin "$branch" 2>/dev/null; then
  git read-tree FETCH_HEAD
  parent=(-p FETCH_HEAD)
else
  git read-tree --empty
fi
for png in "$out"/*.png; do
  git update-index --add --cacheinfo "100644,$(git hash-object -w "$png"),pr-$pr/$(basename "$png")"
done
commit="$(git commit-tree "$(git write-tree)" ${parent[@]+"${parent[@]}"} -m "Screenshots for pull request #$pr")"
git push -q origin "$commit:refs/heads/$branch"
printf '%s' "$tables"

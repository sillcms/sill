#!/usr/bin/env bash
# usage: scripts/pr-screenshots.sh [--dry-run] <pr-number> <list-file>
# Capture each listed page at desktop and mobile size, commit the PNGs to the pr-screenshots branch
# under pr-<number>/ and print Markdown tables for the pull request body.
#
# The branch is public and keeps every image: capture only local seed content and a local admin, never
# real content or a real admin. Without write access to sillcms/sill (a fork), the push goes to your
# fork and the printed URLs do not resolve: use --dry-run and drag the images into the pull request.
#
# Each line of the list file is "<name> <public|admin> <url> <alt text>"; # starts a comment.
#   home        public  http://localhost:8080/           Home page with the latest posts
#   admin-login public  http://localhost:5173/login      Admin sign-in form
#   entries     admin   http://localhost:5173/entries    Entries list signed in as an administrator
# "admin" pages are captured signed in. Set SCREENSHOT_EMAIL and SCREENSHOT_PASSWORD, or leave them
# unset against a local admin and a local database (DATABASE_URL, else .env) and the script creates
# screenshots@example.com with the sill CLI and gives it a fresh random password.
# Start the Astro dev server with its toolbar off (see skills/building-cms-site), or it is captured.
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

# url_host prints the host of a URL. Userinfo in an http(s) URL is refused, so "localhost:x@" cannot
# hide the real host.
url_host() {
  local rest="${1#*://}"
  rest="${rest%%[/?#]*}"
  case "$1" in
    http://* | https://*) case "$rest" in *@*) return 1 ;; esac ;;
    *) rest="${rest##*@}" ;;
  esac
  case "$rest" in
    \[*)
      rest="${rest%%]*}"
      printf '%s' "${rest#\[}"
      ;;
    *) printf '%s' "${rest%%:*}" ;;
  esac
}

is_local() {
  case "$1" in localhost | 127.0.0.1 | ::1) return 0 ;; esac
  return 1
}

admin_origin=""
while read -r name kind url _ || [ -n "$name" ]; do
  case "$name" in "" | \#*) continue ;; esac
  case "$name" in *[!a-z0-9-]*) echo "pr-screenshots: name must be lowercase letters, digits and dashes: $name" >&2; exit 2 ;; esac
  case "$kind" in public | admin) ;; *) echo "pr-screenshots: kind must be public or admin: $name" >&2; exit 2 ;; esac
  if [ "$kind" = admin ] && [ -z "$admin_origin" ]; then
    admin_origin="$(printf '%s' "$url" | sed -E 's|^(https?://[^/?#]+).*|\1|')"
  fi
done <"$list"

sill() {
  (cd "$root/api" && go run ./cmd/sill "$@")
}

# The sill CLI migrates the database it opens and adds an administrator to it, so that database must
# be local too, not only the admin URL.
create_local_user() {
  local email="$1" db_url="${DATABASE_URL:-}" env_file db_host
  # The CLI runs in api/ and loads ../.env, then .env; neither overrides the environment.
  for env_file in "$root/.env" "$root/api/.env"; do
    if [ -z "$db_url" ] && [ -f "$env_file" ]; then
      db_url="$(sed -n 's/^DATABASE_URL=//p' "$env_file" | tail -n 1 | tr -d "\"'")"
    fi
  done
  db_host="$(url_host "$db_url")" || db_host=""
  if ! is_local "$db_host"; then
    echo "pr-screenshots: DATABASE_URL is not on localhost; set SCREENSHOT_EMAIL and SCREENSHOT_PASSWORD instead" >&2
    exit 1
  fi
  if ! sill users list | awk 'NR > 1 { print $2 }' | grep -qxF "$email"; then
    sill user create --email "$email" --name "Screenshots" --role administrator >/dev/null
  fi
}

sign_in() {
  local email="${SCREENSHOT_EMAIL:-}" password="${SCREENSHOT_PASSWORD:-}" host token
  if ! host="$(url_host "$admin_origin")"; then
    echo "pr-screenshots: admin URL must not contain user info: $admin_origin" >&2
    exit 2
  fi
  if [ -n "$email" ] && [ -n "$password" ]; then
    case "$admin_origin" in
      http://*)
        is_local "$host" || { echo "pr-screenshots: refusing to send a password over http to $host" >&2; exit 1; }
        ;;
    esac
  else
    is_local "$host" || { echo "pr-screenshots: set SCREENSHOT_EMAIL and SCREENSHOT_PASSWORD for $admin_origin" >&2; exit 1; }
    email=screenshots@example.com
    password="$(openssl rand -hex 16)"
    create_local_user "$email"
    token="$(sill user reset-link --admin-url "$admin_origin" "$email" | sed -n 's/.*#token=//p')"
    [ -n "$token" ] || { echo "pr-screenshots: could not create a reset link for $email" >&2; exit 1; }
    jq -n --arg t "$token" --arg p "$password" '{token: $t, password: $p}' |
      curl -fsS -o /dev/null -H 'Content-Type: application/json' -H 'X-CMS-CSRF: 1' --data @- "$admin_origin/api/v1/admin/password-reset"
  fi
  jq -n --arg e "$email" --arg p "$password" '{email: $e, password: $p}' |
    curl -fsS -o /dev/null -c "$out/cookies.txt" -H 'Content-Type: application/json' -H 'X-CMS-CSRF: 1' --data @- "$admin_origin/api/v1/admin/session"
  awk '$6 == "cms_session" { print $7 }' "$out/cookies.txt" |
    jq -R --arg host "$host" \
      '{cookies: [{name: "cms_session", value: ., domain: $host, path: "/", expires: -1, httpOnly: true, secure: false, sameSite: "Lax"}], origins: []}' \
      >"$out/session.json"
  [ -s "$out/session.json" ] || { echo "pr-screenshots: sign-in to $admin_origin failed" >&2; exit 1; }
}

[ -z "$admin_origin" ] || sign_in
bunx "$playwright" install chromium >/dev/null

tables=""
while read -r name kind url alt || [ -n "$name" ]; do
  case "$name" in "" | \#*) continue ;; esac
  storage=()
  [ "$kind" = admin ] && storage=(--load-storage "$out/session.json")
  for size in desktop:1440,900 mobile:390,844; do
    bunx "$playwright" screenshot ${storage[@]+"${storage[@]}"} --viewport-size "${size#*:}" --full-page --wait-for-timeout 1500 \
      "$url" "$out/$name-${size%%:*}.png" </dev/null >/dev/null
  done
  alt="$(printf '%s' "${alt:-$name}" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' -e 's/"/\&quot;/g' -e 's/|/\&#124;/g')"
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

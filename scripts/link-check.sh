#!/usr/bin/env bash
# Builds the site with OUTPUT=static against seeded content in two languages and checks
# its links, canonicals, hreflang, sitemaps and robots.txt.
# Usage: scripts/link-check.sh (local docker postgres) or LINK_CHECK_DATABASE_URL=postgres://... scripts/link-check.sh
# The database is wiped: point it at a throwaway one, never at real content.
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
# shellcheck disable=SC1091
. "$script_dir/pg-url.sh"
cd "$script_dir/.."

if [ -z "${LINK_CHECK_DATABASE_URL:-}" ]; then
  db="cms_linkcheck_$(pwd | cksum | cut -d' ' -f1)"
  docker exec go-laravel-postgres-1 psql -U cms -d cms -qc "CREATE DATABASE $db" >/dev/null 2>&1 || true
  LINK_CHECK_DATABASE_URL="postgres://cms:cms@localhost:5442/$db?sslmode=disable"
fi
export DATABASE_URL="$LINK_CHECK_DATABASE_URL" PGOPTIONS="-c client_min_messages=warning"
if ! pg_url_parse LINK_CHECK "$DATABASE_URL"; then
  echo "link check: LINK_CHECK_DATABASE_URL must be a postgres:// or postgresql:// URL" >&2
  exit 2
fi
api_port="${LINK_CHECK_API_PORT:-18795}"
site_url="https://link-check.example/"
work=$(mktemp -d)
# Set LINK_CHECK_OUT_DIR to keep the built site for a closer look after a failure.
site="${LINK_CHECK_OUT_DIR:-$work/site}"
api_pid=""
cleanup() {
  if [ -n "$api_pid" ]; then kill "$api_pid" 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

pg_url_exec LINK_CHECK psql -v ON_ERROR_STOP=1 -qc "DROP SCHEMA public CASCADE; CREATE SCHEMA public;" >/dev/null

(cd api && go build -o "$work/server" ./cmd/server && go build -o "$work/sill" ./cmd/sill)
admin_token=$("$work/sill" user create --email link-check@example.test --name "Link check" --role administrator |
  sed -n 's/^token: //p')
pg_url_exec LINK_CHECK psql -v ON_ERROR_STOP=1 -qc "INSERT INTO languages (code, url_prefix) VALUES ('de', 'de')" >/dev/null

(
  cd "$work"
  LISTEN_ADDR="127.0.0.1:$api_port" SITE_LISTEN_ADDR="127.0.0.1:$((api_port + 1))" \
    SESSION_ENCRYPTION_KEY="${SESSION_ENCRYPTION_KEY:-link-check-session-key-0123456789}" \
    TOTP_ENCRYPTION_KEY="${TOTP_ENCRYPTION_KEY:-link-check-totp-key-0123456789}" \
    SITE_URL="$site_url" MEDIA_DIR="$work/media" LOG_REQUESTS=false exec ./server
) >"$work/api.log" 2>&1 &
api_pid=$!
api_url="http://127.0.0.1:$api_port"
for _ in $(seq 1 60); do
  if curl -fs "$api_url/healthz" >/dev/null; then break; fi
  if ! kill -0 "$api_pid" 2>/dev/null; then cat "$work/api.log"; exit 1; fi
  sleep 0.5
done
curl -fs "$api_url/healthz" >/dev/null || { cat "$work/api.log"; exit 1; }

CMS_API_URL="$api_url" CMS_ADMIN_TOKEN="$admin_token" bun scripts/link-check-seed.ts

(
  cd web
  bun install --frozen-lockfile >/dev/null
  OUTPUT=static ASTRO_OUT_DIR="$site" SITE_URL="$site_url" CMS_API_URL="$api_url" \
    CMS_MEDIA_URL="http://127.0.0.1:$((api_port + 1))" \
    ASTRO_TELEMETRY_DISABLED=1 bun run build >"$work/build.log" 2>&1 || { cat "$work/build.log"; exit 1; }
)

# The pages scripts/link-check-seed.ts guarantees, comma-joined per translation group.
bun scripts/link-check.ts "$site" "$site_url" /,/de/ /about/,/de/ueber-uns/ /blog/hello/,/de/blog/hallo/ /blog/,/de/blog/ /contact/

mkdir "$work/web"
tar -C web --exclude=./node_modules --exclude=./dist --exclude=./.astro -cf - . | tar -C "$work/web" -xf -
ln -s "$PWD/web/node_modules" "$work/web/node_modules"

cat >"$work/web/src/themes/starter/search.astro" <<'EOF'
<p class="link-check-search-override">link-check-search-override</p>
EOF
cat >"$work/web/src/themes/starter/404.astro" <<'EOF'
<p>link-check-404-override</p>
EOF
cat >"$work/web/src/themes/starter/fallback-search.astro" <<'EOF'
<p>link-check-search-fallback</p>
EOF
cat >"$work/web/src/themes/starter/fallback-not-found.astro" <<'EOF'
<p>link-check-404-fallback</p>
EOF
sed 's|"./search\.astro"|"./fallback-search.astro"|' "$work/web/src/themes/starter/index.ts" >"$work/index.ts"
mv "$work/index.ts" "$work/web/src/themes/starter/index.ts"
sed 's|"./404\.astro"|"./fallback-not-found.astro"|' "$work/web/src/themes/starter/index.ts" >"$work/index.ts"
mv "$work/index.ts" "$work/web/src/themes/starter/index.ts"
# Static export has no search route, so this noindex page renders the resolved
# templates only for the build-time resolution check.
cat >"$work/web/src/pages/template-resolution-test.astro" <<'EOF'
---
import { getTheme, type SearchProps, type ThemeComponent } from "../themes";
import { themeTemplate } from "../themes/template-modules";

const theme = getTheme();
const SearchTemplate = (themeTemplate(theme.meta.key, { kind: "search" })?.component ?? theme.Search) as ThemeComponent<SearchProps>;
const langs = [{ code: "en", url_prefix: "", is_default: true, direction: "ltr" as const }];
const settings = { languages: {} };
const canonical = new URL("/template-resolution-test/", Astro.site?.href ?? "http://localhost/").href;
---
<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="robots" content="noindex" />
    <link rel="canonical" href={canonical} />
    <title>Template resolution test</title>
  </head>
  <body>
    <SearchTemplate lang="en" langs={langs} settings={settings} query="" />
  </body>
</html>
EOF

(
  cd "$work/web"
  OUTPUT=static ASTRO_OUT_DIR="$work/probe-site" SITE_URL="$site_url" CMS_API_URL="$api_url" \
    CMS_MEDIA_URL="http://127.0.0.1:$((api_port + 1))" SITE_THEME=starter \
    ASTRO_TELEMETRY_DISABLED=1 bun run build >"$work/probe-build.log" 2>&1 || { cat "$work/probe-build.log"; exit 1; }
)

test_page="$work/probe-site/template-resolution-test/index.html"
if ! grep -q "link-check-search-override" "$test_page" 2>/dev/null; then
  echo "link check: search.astro override did not resolve in the static build" >&2
  exit 1
fi
if ! grep -q "link-check-404-override" "$work/probe-site/404.html" 2>/dev/null; then
  echo "link check: 404.astro override did not resolve in the static build" >&2
  exit 1
fi

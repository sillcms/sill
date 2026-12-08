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
restore_templates() {
  if [ -f "$work/search.astro.original" ]; then cp "$work/search.astro.original" web/src/themes/starter/search.astro; fi
  if [ -f "$work/404.astro.original" ]; then cp "$work/404.astro.original" web/src/themes/starter/404.astro; fi
  if [ -f "$work/template-resolution-test.added" ]; then rm -f web/src/pages/template-resolution-test.astro; fi
}
cleanup() {
  restore_templates
  if [ -n "$api_pid" ]; then kill "$api_pid" 2>/dev/null || true; fi
  rm -rf "$work"
}
trap cleanup EXIT

pg_url_exec LINK_CHECK psql -v ON_ERROR_STOP=1 -qc "DROP SCHEMA public CASCADE; CREATE SCHEMA public;" >/dev/null

(cd api && go build -o "$work/server" ./cmd/server && go build -o "$work/cms" ./cmd/cms)
admin_token=$("$work/cms" user create --email link-check@example.test --name "Link check" --role administrator |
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

cp web/src/themes/starter/search.astro "$work/search.astro.original"
cp web/src/themes/starter/404.astro "$work/404.astro.original"
cat >web/src/themes/starter/search.astro <<'EOF'
---
import SearchResults from "../../components/SearchResults.astro";
import type { Language, SearchResult, SiteSettings } from "../../lib/cms";

interface Props {
  lang: string;
  langs: Language[];
  settings: SiteSettings;
  query: string;
  result?: SearchResult;
}
const { lang, langs, settings, query, result } = Astro.props;
---
<div class="link-check-search-override">
  <SearchResults lang={lang} langs={langs} settings={settings} query={query} result={result} />
</div>
<style>
  .link-check-search-override {
    color: rgb(1, 2, 3);
  }
</style>
EOF
cat >web/src/themes/starter/404.astro <<'EOF'
<p>link-check-404-override</p>
EOF
if [ -e web/src/pages/template-resolution-test.astro ]; then
  echo "link check: web/src/pages/template-resolution-test.astro already exists" >&2
  exit 1
fi
# Static export has no search route, so this noindex page renders the resolved
# templates only for the build-time resolution check.
cat >web/src/pages/template-resolution-test.astro <<'EOF'
---
import { getTheme, type NotFoundProps, type SearchProps, type ThemeComponent } from "../themes";
import { themeTemplate } from "../themes/template-modules";

const theme = getTheme();
const SearchTemplate = themeTemplate(theme.meta.key, { kind: "search" })?.component as ThemeComponent<SearchProps> | undefined;
const NotFoundTemplate = themeTemplate(theme.meta.key, { kind: "not-found" })?.component as ThemeComponent<NotFoundProps> | undefined;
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
    {SearchTemplate ? <SearchTemplate lang="en" langs={langs} settings={settings} query="" /> : <p>search template unresolved</p>}
    {NotFoundTemplate ? <NotFoundTemplate langs={langs} settings={settings} /> : <p>404 template unresolved</p>}
  </body>
</html>
EOF
touch "$work/template-resolution-test.added"

(
  cd web
  bun install --frozen-lockfile >/dev/null
  OUTPUT=static ASTRO_OUT_DIR="$site" SITE_URL="$site_url" CMS_API_URL="$api_url" \
    CMS_MEDIA_URL="http://127.0.0.1:$((api_port + 1))" SITE_THEME=starter \
    ASTRO_TELEMETRY_DISABLED=1 bun run build >"$work/build.log" 2>&1 || { cat "$work/build.log"; exit 1; }
)
restore_templates

test_page="$site/template-resolution-test/index.html"
if ! grep -q "link-check-search-override" "$test_page" 2>/dev/null; then
  echo "link check: search.astro override did not resolve in the static build" >&2
  exit 1
fi
if ! grep -q "link-check-404-override" "$test_page" 2>/dev/null; then
  echo "link check: 404.astro override did not resolve in the static build" >&2
  exit 1
fi

# The pages scripts/link-check-seed.ts guarantees, comma-joined per translation group.
bun scripts/link-check.ts "$site" "$site_url" /,/de/ /about/,/de/ueber-uns/ /blog/hello/,/de/blog/hallo/ /blog/,/de/blog/ /contact/

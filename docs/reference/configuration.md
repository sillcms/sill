# Configuration

All settings are environment variables. `.env.example` lists them with safe local values.

## Variables

| Variable | Default | Meaning |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL connection string |
| `TEST_DATABASE_URL` | none | Test database; tests skip cleanly without it |
| `LISTEN_ADDR` | `:8795` | Admin/public JSON API listener |
| `SITE_LISTEN_ADDR` | `:8080` | Public front-door listener |
| `RENDER_ORIGIN_URL` | `http://localhost:4321` | Private Astro render origin |
| `PUBLIC_TOKEN` | required, 16+ chars | Read-only public API token used by Astro |
| `PAGE_CACHE` | `memory` | Page cache driver: `memory` or `off` (`redis` is reserved for later) |
| `PAGE_CACHE_MAX_MB` | `256` | Memory cache byte bound per instance |
| `PAGE_CACHE_TTL` | `60s` | Fresh lifetime for cached HTML and its `s-maxage` (Go duration, minimum `1s`) |
| `PUBLISHERS` | `cache` | Comma list of publish drivers: `cache`, `webhook` |
| `DEPLOY_HOOK_URL` | empty | Static export/CI hook; required when `webhook` is enabled |
| `DEPLOY_HOOK_SECRET` | empty | Optional HMAC secret for `X-CMS-Signature` |
| `DEPLOY_DEBOUNCE` | `30s` | Quiet period before a batch of content tags publishes |
| `CMS_API_URL` | `http://localhost:8795` | API base URL used by the Astro renderer |
| `CMS_PUBLIC_TOKEN` | none | Astro-side copy of the public read token |
| `MEDIA_DRIVER` | `local` | Media storage driver (`local` only) |
| `MEDIA_DIR` | `./data/media` | Local media storage directory |
| `MEDIA_MAX_MB` | `10` | Maximum upload size in MiB |
| `SITE_THEME` | `modern-minimalist` | Theme key from `web/src/themes/themes.json`, read by the Astro renderer; unknown values use the default |
| `SITE_AI_SEARCH` | `yes` | Allow (`yes`) or block (`no`) AI search and answer crawlers; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |
| `SITE_AI_INPUT` | `yes` | Allow (`yes`) or block (`no`) user-triggered AI agents; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |
| `SITE_AI_TRAIN` | `no` | Allow (`yes`) or reserve (`no`) use for model training; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |

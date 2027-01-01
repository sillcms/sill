# Configuration

All settings are environment variables. `.env.example` lists them with safe local values.

## Session encryption key

`APP_ENV` defaults to `production`, and a server whose `APP_ENV` is unset or `production` refuses to start without `SESSION_ENCRYPTION_KEY`. Generate a dedicated key with `openssl rand -hex 32`; the key can be any independent random value of at least 16 characters. A repeated pattern or fewer than four different characters is refused as easy to guess, and so is a character run, keyboard row or common word when that one piece is at least half as long as the key.

Upgrade note: set `SESSION_ENCRYPTION_KEY` before deploying this version, or the server will not start.

## Variables

| Variable | Default | Meaning |
|---|---|---|
| `APP_ENV` | `production` | Application environment: `production` or `development`; production requires `SESSION_ENCRYPTION_KEY`. `development` lets the front door serve an `astro dev` renderer: it passes that server's module paths on with their query |
| `DATABASE_URL` | required | PostgreSQL connection string. It also carries the pool size and session timeouts; see [Database connections](#database-connections) |
| `TEST_DATABASE_URL` | none | Test database; tests skip cleanly without it |
| `LISTEN_ADDR` | `:8795` | Admin JSON API listener |
| `SITE_LISTEN_ADDR` | `:8080` | Public front-door listener |
| `RENDER_ORIGIN_URL` | `http://localhost:4321` | Private Astro render origin in live mode |
| `SITE_URL` | `http://localhost:8080` | Absolute public origin of the site, used for canonical URLs, absolute URLs in content and the untokened public API, and Web Bot Auth's key-directory URL. It must have no query or fragment: the server refuses to start with one. Treat it as trusted: see [What the server fetches from `SITE_URL`](#what-the-server-fetches-from-site_url) |
| `SITE_RENDER_MODE` | `live` | Public rendering mode, `live` or `static`, until an administrator saves the `render_mode` site setting |
| `PUBLIC_INTERACTIVE_ORIGIN` | empty | Exact absolute http(s) origin that serves the interactive comment form while the site is static, such as `https://forms.example.com`; empty keeps comment forms out of static exports. No credentials, path, query, fragment or wildcard. When set, `RENDER_ORIGIN_URL` must be set explicitly because the renderer still renders the form. In live mode it does not change where the form is served or which origin may post it; when the renderer also has it, the form pages link back to the entry at `SITE_URL` |
| `PUBLIC_API_RATE` | `120` | Untokened public API requests allowed per client IP per minute; `0` disables that API |
| `PUBLIC_SEARCH_RATE` | `60` | Public search requests the API accepts per client per minute (client keyed like `PUBLIC_API_RATE`); `0` means unlimited here (unlike `PUBLIC_API_RATE`, where `0` disables the API). Counted per API instance |
| `ADMIN_SEARCH_RATE` | `120` | Admin search requests per signed-in user per minute; `0` means unlimited. Counted per API instance |
| `ENTRY_SAVE_RATE` | `120` | Entry creates, duplicates, saves and autosaves, and calls of MCP tools that write, per signed-in user per minute (the editor autosaves at most every 2 seconds); `0` means unlimited. Counted per API instance |
| `TOKEN_MAX_LIFETIME` | empty | Maximum API token lifetime (Go duration, at least `1s`, e.g. `720h`). New tokens without an expiry or with a later one get expiry capped to it, and tokens older than it stop authenticating; empty turns it off |
| `ADMIN_NETWORK_ACCESS` | empty | The [network access rule](#network-access-in-configuration) as one JSON or YAML document, in place of the rule in the admin; or `off`, the way back in after a wrong rule. With `off` no network or sign-in gateway rule is applied to admin, sign-in, MCP or OAuth requests, and the stored one can still be changed. Set it on every server of the site: a rule saved through a server with `off` needs no confirmation and applies at once on servers without it |
| `ADMIN_NETWORK_ACCESS_FILE` | empty | Path of the same JSON or YAML document in a file. Setting it with a document in `ADMIN_NETWORK_ACCESS` refuses startup; `ADMIN_NETWORK_ACCESS=off` wins and the file is not read |
| `TRUSTED_PROXIES` | empty | Comma-separated proxy CIDRs whose `X-Forwarded-For` values are trusted when the server reads the caller address for rate limits and allowed networks; empty trusts none |
| `PAGE_CACHE` | `memory` | Page cache driver: `memory`, `redis` or `off`. `redis` shares one cache between API instances |
| `PAGE_CACHE_MAX_MB` | `256` | Memory cache byte bound per instance; ignored by `redis`, whose `maxmemory` setting bounds it |
| `PAGE_CACHE_REDIS_URL` | empty | `redis://` or `rediss://` URL of the Redis or Valkey server; required when `PAGE_CACHE=redis` |
| `PAGE_CACHE_TTL` | empty | One lifetime for every page kind that has none saved in **Settings > Cache** (Go duration, minimum `1s`). It does not change the search page, the public API and redirects. Empty: each kind has [its own default](../guides/caching-and-publishing.md#cache-lifetimes) |
| `PUBLISHERS` | `cache` | Comma list of publish drivers: `cache`, `static`, `pages`, `cdn`; static mode requires `static`, and `pages` requires `static`. `webhook` is still accepted for existing configurations, but deploy hooks run from `DEPLOY_HOOKS` or `DEPLOY_HOOK_URL` without it |
| `CDN_PURGE_URL` | empty | Purge endpoint of the CDN in front of the site, an absolute http(s) URL; required when `PUBLISHERS` includes `cdn`. See [Purging a CDN](../guides/caching-and-publishing.md#purging-a-cdn) |
| `CDN_PURGE_METHOD` | `POST` | HTTP method of the purge request: `POST`, `PUT`, `PATCH` or `DELETE` |
| `CDN_PURGE_AUTH_HEADER` | `Authorization` | Header that carries `CDN_PURGE_AUTH` |
| `CDN_PURGE_AUTH` | empty | Secret header value for the purge request, such as `Bearer <token>`; empty sends no auth header |
| `CDN_PURGE_FIELD` | `tags` | JSON key holding the tag list in the purge request body |
| `CDN_TAG_HEADER` | `Cache-Tag` | Response header the front door puts page tags in while `cdn` is configured; must be an HTTP header name other than `Cache-Control`. `Surrogate-Key` is space-separated, others comma-separated |
| `DEPLOY_HOOKS` | empty | Comma-separated deploy hooks as `name=absolute http(s) URL`. Names start with a letter or digit and then allow letters, digits, `.`, `_` and `-`. Each hook can be turned off or made manual-only through the admin API; its URL never enters the database. The admin API returns a masked URL: the scheme, host and every path segment but the last stay readable, and so do the last 4 characters of a last segment longer than 4. Credentials, the query string and the fragment are left out. Put the secret of a hook you control in the last path segment or the query string |
| `DEPLOY_HOOK_URL` | empty | Legacy single deploy hook URL, listed and managed as the hook named `default`; `DEPLOY_HOOKS` or this variable is required when `webhook` is enabled. Do not also name a `DEPLOY_HOOKS` entry `default` |
| `DEPLOY_HOOK_SECRET` | empty | Optional HMAC secret for deploy hook signatures; required when `PUBLISHERS` includes `webhook` for compatibility with the original single-hook driver |
| `ANALYTICS_API_KEY` | empty | Optional analytics provider API key. It stays in server configuration and is never stored in the database or returned by the API; the analytics status exposes only whether it is set |
| `ANALYTICS_API_URL` | `https://plausible.io` | Base URL of the Plausible Stats API the hourly analytics sync calls. Set it for a self-hosted Plausible. Must be an http or https URL |
| `CMS_SIGNING_KEY` | empty | Optional base64-encoded 32-byte Ed25519 seed for Web Bot Auth. Create one with `openssl genpkey -algorithm ed25519 -outform DER \| tail -c 32 \| base64`. Empty disables the key directory and outgoing Web Bot Auth signatures |
| `SESSION_ENCRYPTION_KEY` | required in production | Secret (at least 16 characters) encrypting rotated session successor tokens, the signing secrets of [outgoing webhooks](../guides/webhooks.md), a stored publishing host key and the key that signs visitor comment forms in the database. Stop every server before you change it: servers with different values replace each other's comment form key, and some comment forms are refused until all have restarted. After you change it, webhook deliveries fail until you [change the signing secret](../guides/webhooks.md#change-the-signing-secret) of each endpoint; a stored publishing host key is switched off with automatic publishing when the server next tries to use it, and needs replacing. The next start also makes a new comment form key, so a form opened before is refused once and the visitor sends it again. Use a dedicated long random value independent of `PUBLIC_TOKEN`; in development, empty generates a random key for each process |
| `TWO_FACTOR_ENABLED` | `false` | Enables the two-step verification API. It is off by default until the admin screens ship. While off, sign-in skips the authenticator code even for enrolled users; turning it back on restores the code step for them |
| `TOTP_ENCRYPTION_KEY` | required in production when enabled | Secret (at least 16 characters) encrypting authenticator TOTP secrets in the database; use an independent long random value, such as the output of `openssl rand -hex 32`. A value that is easy to guess is refused, as for `SESSION_ENCRYPTION_KEY`. Before you upgrade with such a value, follow [these steps](../api/upgrading.md#replace-a-totp_encryption_key-the-start-check-refuses). In development, empty generates a random key for each process. Changing the key makes existing authenticator secrets unreadable, so the code step returns 409 `two-step verification key changed`; set a fixed key in development before enrolling. A different key cannot open existing secrets. When many users are unreadable at once, check whether the original key can be restored before resetting anyone: restoring it keeps the enrollments, while a reset removes them. Otherwise those users sign in with a recovery code or are [reset by an administrator](api.md#two-step-verification), then enroll again. Releases before [#340](https://github.com/sillcms/sill/issues/340) sealed secrets under an unlabelled key. From the release that ships [#347](https://github.com/sillcms/sill/issues/347), a code check no longer opens that key: at startup the server re-seals every such secret under the current key, without a code, before it serves a request, and logs `auth.two_factor_resealed` with the counts. A row neither key opens is left alone and counted as `unreadable`; that user needs the same reset. Upgrade straight from a release before #340 with every replica stopped, so an old replica cannot seal a new secret under the old key after the re-seal ran |
| `TOTP_ISSUER` | `Sill` | Issuer authenticator apps show for CMS accounts |
| `PASSKEYS_ENABLED` | `false` | Enables passkey registration, sign-in and management. It is off by default until the admin screens ship |
| `WEBAUTHN_RP_ID` | required when passkeys are enabled | Relying-party ID passkeys are bound to: the effective domain without scheme, port or path, such as `cms.example.com` |
| `WEBAUTHN_ORIGINS` | required when passkeys are enabled | Comma-separated absolute `http(s)` origins allowed to use passkeys, without credentials, paths, queries or fragments, such as `https://cms.example.com` |
| `OIDC_ISSUER_URL` | empty (OpenID Connect sign-in off) | Issuer URL of the OpenID Connect provider admins can sign in with, such as `https://accounts.google.com`. Sill reads the provider's discovery document from it on the first sign-in, so any standard provider works. Use `https`; `http` is accepted only for `localhost` or a loopback IP, and another `http` issuer stops startup. The sign-in, token and key addresses in the document, and every redirect the provider answers Sill with, follow the same rule, and may be on `localhost` or a loopback IP only when the issuer is; sign-in fails otherwise |
| `OIDC_CLIENT_ID` | required with `OIDC_ISSUER_URL` | Client ID of the app registered with the provider |
| `OIDC_CLIENT_SECRET` | required with `OIDC_ISSUER_URL` | Client secret of that app. Sign-ins started before the secret changes fail and must be started again |
| `OIDC_PROVIDER_NAME` | `Google` for Google's issuer, otherwise required | Name on the "Sign in with" button, on accounts whose email the provider manages, and in login history rows recorded while it is configured |
| `OIDC_CALLBACK_URL` | `ADMIN_URL` + `/api/v1/admin/session/oidc/callback` | Redirect URI to register with the provider |
| `OIDC_RETURN_ORIGINS` | empty | Comma-separated absolute `http(s)` origins, besides `ADMIN_URL`'s, that a sign-in may return to |
| `OIDC_SELECT_ACCOUNT` | `true` | Connects ask the provider for its account chooser unless discovery says the value is unsupported; set `false` when the provider refuses `prompt=select_account` |
| `OIDC_PROVIDERS` | empty | Comma-separated keys of further OpenID Connect providers, at most 5. A key has 1 to 30 lower-case letters, digits and hyphens; `main` and `provider` are reserved. The key `github` may name an OpenID Connect provider while GitHub sign-in is off; setting `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` with that key in `OIDC_PROVIDERS` stops startup until the key is renamed. Each key needs `OIDC_<KEY>_ISSUER_URL`, `OIDC_<KEY>_CLIENT_ID`, `OIDC_<KEY>_CLIENT_SECRET` and, outside Google, `OIDC_<KEY>_NAME`, with `<KEY>` the key in upper case and hyphens as underscores (key `team-eu` uses `OIDC_TEAM_EU_ISSUER_URL`). The name is stored in login history rows recorded while it is configured. `OIDC_<KEY>_SELECT_ACCOUNT` is optional and works as above. Two keys with the same environment names, or two providers with the same issuer with or without its last slash or in Google's old spelling, stop startup. Register `ADMIN_URL` + `/api/v1/admin/session/oidc/callback/<key>` with the provider. A further provider signs in only an account already connected on Account security; it never creates or links one at sign-in and never starts managing an email address |
| `GITHUB_CLIENT_ID` | empty (GitHub sign-in off) | Client ID of the GitHub OAuth app admins can connect and sign in with. Required together with `GITHUB_CLIENT_SECRET`. Register `ADMIN_URL` + `/api/v1/admin/session/oidc/callback/github` as the app's authorization callback URL. GitHub signs in only an account already connected on Account security; it creates none, links none by email, accepts no invite and manages no email address |
| `GITHUB_CLIENT_SECRET` | required with `GITHUB_CLIENT_ID` | Client secret of the GitHub OAuth app. Sign-ins started before the secret changes fail and must be started again |
| `SESSION_RETENTION` | `2160h` (90 days) | How long login history is kept in PostgreSQL before the daily cleanup archives or deletes it; the same job deletes sign-in alerts of that age, expired sessions and expired OAuth codes, authorization states and tokens (Go duration) |
| `AUDIT_LOG_DAYS` | `365` | How many days the [audit log](../guides/admin.md#read-the-audit-log) of admin writes is kept in PostgreSQL before the daily cleanup archives or deletes it, from 1 to 36500 |
| `LOG_ARCHIVE_DIR` | empty (off) | Private directory where expired audit log, login history, redirect hit and not-found rows are written as Parquet files before deletion. The server creates it, but the directory above it must exist and be readable to the server. It must not be inside or contain `MEDIA_DIR`, `STATIC_OUTPUT_DIR` or `WEB_DIR`, also through symlinks or with other letter case; the server refuses to start otherwise. Every API replica must see the same directory, or each keeps its own archive |
| `LOG_ARCHIVE_DAYS` | `0` (keep forever) | How many days each log archive part is kept after it was written, at most 36500; `0` keeps files forever |
| `MAIL_DRIVER` | empty (no email) | How the server sends email: `smtp`, `log` or empty. Empty keeps notifications in the admin only and makes email change requests and admin-sent password resets answer 503. `log` writes every message, body and links included, to the log instead of sending it; it needs `APP_ENV=development` |
| `MAIL_FROM` | required when `MAIL_DRIVER` is set | Sender address, such as `Sill <noreply@example.com>`. An administrator can save another name and address in the admin, and [those are used instead](../guides/email.md#set-the-sender), except for a mail whose saved sender [the mail server refuses](../guides/email.md#when-the-mail-server-refuses-the-sender). The API refuses to start when the name makes the From line longer than the 998 bytes that mail allows |
| `SMTP_HOST` | required for `smtp` | SMTP server host |
| `SMTP_PORT` | `587` | SMTP server port |
| `SMTP_TLS` | `starttls` | `starttls` upgrades the connection with STARTTLS (usually port 587) and refuses to send when the server does not offer it, unless `SMTP_HOST` is a loopback address such as `localhost`; `tls` speaks TLS from the start (usually port 465) |
| `SMTP_USERNAME` | empty | SMTP user name; empty skips authentication |
| `SMTP_PASSWORD` | empty | SMTP password |
| `RESEND_WEBHOOK_SECRET` | empty | Signing secret of the Resend webhook that [reports returned mail](../guides/email.md#learn-of-returned-mail). It starts with `whsec_`; the server refuses to start with another form. While it is empty, the webhook answers `404` |
| `MAILGUN_WEBHOOK_SIGNING_KEY` | empty | HTTP webhook signing key of the Mailgun account, for the same reports from Mailgun, at least 16 characters. While it is empty, the webhook answers `404` |
| `ADMIN_URL` | `http://localhost:5173`; required when `MAIL_DRIVER` is set and `APP_ENV=production` | Absolute `http(s)` URL of the admin app. Invite and password links point here, including links copied from the admin; sign-in redirects and mail webhook URLs are built from it. In production the server warns at startup when it is unset without a mail driver, because those links point to the local default |
| `WEBHOOK_ALLOW_PRIVATE_ADDRESSES` | `false` | Lets outgoing webhooks use loopback, private, link-local and other non-public addresses, when saving an endpoint and when delivering. For local development only: the server refuses to start when it is `true` and `APP_ENV` is `production` (the default) |
| `DEPLOY_DEBOUNCE` | `1s` when `PUBLISHERS` is only `cache` and no deploy hook is configured, `30s` otherwise | Wait after a change before it is published, so changes made together publish in one run. The job queue looks for due work every few seconds, so a change can take a few seconds longer |
| `STATIC_OUTPUT_DIR` | `./data/site` | Static build output parent containing `builds/` and the `current` symlink; with several API replicas it must be shared storage |
| `WEB_DIR` | `../web` | Astro project directory used by the static publisher |
| `STATIC_BUILD_CMD` | `bun run build` | Command the static publisher runs in `WEB_DIR` |
| `STATIC_BUILD_TIMEOUT` | `10m` | Maximum runtime of one static build (Go duration) |
| `CLOUDFLARE_ACCOUNT_ID` | empty | Cloudflare account id for the `pages` publisher's environment connection. `CLOUDFLARE_ACCOUNT_ID`, `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_PAGES_PROJECT` are set together or left out together; when `PUBLISHERS` includes `pages`, setting only some of them refuses startup |
| `CLOUDFLARE_API_TOKEN` | empty | Cloudflare API token for the `pages` publisher's environment connection, with only the account's Cloudflare Pages Edit permission. When all three variables are set, this connection is used instead of the stored one. It stays in server configuration and is never stored in the database or returned by the API |
| `CLOUDFLARE_PAGES_PROJECT` | empty | Existing Cloudflare Pages project name for the environment connection. When all three variables are empty, the `pages` publisher uses the connection stored in the admin; without one it does not upload. The publisher never creates the project |
| `CLOUDFLARE_PAGES_BRANCH` | `main` | Branch name passed to `wrangler pages deploy` for the environment-configured connection; use the project's production branch for the project address. A stored connection ignores it and reads the project's current production branch before each upload |
| `CMS_API_URL` | `http://localhost:8795` | API base URL used by the front door, Astro renderer and static publisher |
| `MCP_PUBLIC_URL` | empty | The public URL of the MCP endpoint, e.g. `https://cms.example.com/mcp`; empty means the site publishes no MCP discovery files. It must be an absolute `http(s)` URL when set |
| `CMS_MEDIA_URL` | `SITE_URL` | Front door origin the renderer and static builds read `/media/` files from to resize them. Read when the site is built (a build argument of the `web` image), not when it runs; use an internal address such as `http://api:8080` when the public URL is not reachable from the renderer. Resized image URLs name only the `/media/` path, so the API needs no copy of this value. A static build leaves out an image it cannot fetch and logs a warning |
| `MEDIA_DRIVER` | `local` | Media storage driver: `local` or `s3` |
| `MEDIA_DIR` | `./data/media` | Local media storage directory |
| `MEDIA_MAX_MB` | `10` | Maximum upload size in MiB |
| `BACKUP_DIR` | `./data/backups` | Where admin backups are stored, in a `backups` directory below it. Neither may be inside `MEDIA_DIR` (with `MEDIA_DRIVER=local`), `STATIC_OUTPUT_DIR` or `WEB_DIR`, also through symlinks or with other letter case; the server refuses to start otherwise, and when it can't tell where one of these paths leads. The Docker image uses `/data/backups` |
| `BACKUP_INTERVAL` | empty (off) | Time between scheduled backups (Go duration, at least `1h`, e.g. `24h`). An hourly job starts one when no backup was taken within the interval |
| `BACKUP_RETENTION` | `720h` (30 days) | How long a backup file is kept before the hourly job deletes it; the backup stays in the history (Go duration, at least `1h`) |
| `EXPORT_DIR` | `./data/exports` | Local directory for admin content exports and WordPress import uploads (the latter under `wordpress-imports/`; `/var/lib/cms/exports` in the image, on the `exports` compose volume). Downloads go through the admin API only. At startup the server creates it and `MEDIA_DIR` (and `STATIC_OUTPUT_DIR` with the `static` publisher), resolves symlinks, and refuses to start when the export files would sit inside the local media directory, the static output directory or `WEB_DIR`, or one of those would sit inside the export directory, ignoring letter case. Every API replica must see the same directory |
| `LOG_FORMAT` | `json` | Log output format: `json` or `text` |
| `LOG_LEVEL` | `info` | Minimum log level: `debug`, `info`, `warn` or `error` |
| `LOG_REQUESTS` | `true` | Request records on the API and front door: `true` writes one per request, `false` writes none, and lowercase `problems` writes only a status of 400 or above or a request that takes 1 second or longer; for an event stream, the time the response stays open after the handler returns is outside that measurement. The boolean spellings Go accepts keep their true or false meaning; anything else refuses startup. With `problems`, successful fast requests can no longer be counted from the logs; the metrics still count them |
| `OTEL_SERVICE_NAME` | `go-cms` | Service name: `service` on every log record on stdout, and `service.name` on the OpenTelemetry resource of exported logs and metrics |
| `OTEL_RESOURCE_ATTRIBUTES` | empty | OpenTelemetry resource attributes. `service.instance.id` names this server on exported logs and metrics; when it is empty or unreadable, Sill uses a random UUID that changes at each start. The OpenTelemetry SDK also merges the variable's other readable attributes into exported resources |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | OTLP/HTTP endpoint logs and server metrics are also exported to; standard `OTEL_EXPORTER_OTLP_*` variables (including the per-signal `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`, `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, `OTEL_EXPORTER_OTLP_LOGS_HEADERS` and `OTEL_EXPORTER_OTLP_METRICS_HEADERS`) are read by the exporters themselves. `OTEL_EXPORTER_OTLP_HEADERS` goes to both addresses, except where the variable for a signal is set: that one replaces it for the signal, so repeat any shared key there. Exports use gzip by default; `OTEL_EXPORTER_OTLP_COMPRESSION=none` turns compression off, and `OTEL_EXPORTER_OTLP_LOGS_COMPRESSION` or `OTEL_EXPORTER_OTLP_METRICS_COMPRESSION` wins over it for its signal. Values are case-insensitive; the logs exporter reads whitespace exactly, while the metrics exporter trims it. When an endpoint is set and the compression variable that applies to a signal holds a value its exporter does not recognize, startup writes one warning per variable. It names the variable and what is used instead: the general variable when only the one for a signal is wrong, otherwise gzip. It never repeats the value |
| `MONITORING_ALLOW_PRIVATE_ADDRESSES` | `false` | Lets the monitoring service connected in the admin use plain `http` and loopback, private and other non-public addresses, for a collector on the same network; allowed in production. Link-local addresses such as `169.254.169.254` and the cloud metadata addresses `fd00:ec2::254`, `fd00:ec2::23`, `fd20:ce::254`, `100.100.100.200` and `168.63.129.16` stay refused, and the dial-time check refuses a name that resolves inside |
| `MEDIA_S3_ENDPOINT` | AWS endpoint for the region | S3 API endpoint for `s3`; a bare host uses HTTPS, or use an absolute `http(s)` URL. This is not the public media URL |
| `MEDIA_S3_REGION` | `us-east-1` | S3 region (`auto` for Cloudflare R2) |
| `MEDIA_S3_BUCKET` | required for `s3` | S3 bucket name |
| `MEDIA_S3_PREFIX` | empty | Optional key prefix without leading or trailing slashes. Also pass it to the site build with `MEDIA_PUBLIC_URL`, so the image renderer knows the public media base |
| `MEDIA_S3_ACCESS_KEY_ID` | required for `s3` | S3 access key ID |
| `MEDIA_S3_SECRET_ACCESS_KEY` | required for `s3` | S3 secret access key; never exposed to the browser or static build |
| `MEDIA_S3_PATH_STYLE` | `false` | Use path-style bucket addressing, commonly needed for MinIO |
| `MEDIA_PUBLIC_URL` | empty | Optional public CDN/custom-domain origin. When set, `/media/` requests redirect there and the Astro build allows resized images from its host |
| `SITE_THEME` | `starter` | The theme while an administrator has not chosen one in Settings → Theme: `starter`, `business` or `twentytwentyfive`; unknown values use `starter`. See [Themes](../guides/themes.md) |
| `SITE_AI_SEARCH` | `yes` | Allow (`yes`) or block (`no`) AI search and answer crawlers; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |
| `SITE_AI_INPUT` | `yes` | Allow (`yes`) or block (`no`) user-triggered AI agents; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |
| `SITE_AI_TRAIN` | `no` | Allow (`yes`) or reserve (`no`) use for model training; empty means the default; any other value stops the server-mode renderer at startup (`node start.mjs`) and fails a static build |
| `ASTRO_OUT_DIR` | `./dist` | Astro build output override. The static publisher sets this for each build; set it only for a hand-run build |
| `NOT_FOUND_BEACON_URL` | empty | For a static export (`OUTPUT=static`) served by another host: the absolute URL of the front door's not-found beacon, `https://<front door>/api/public/v1/not-found`. The exported 404 page then reports each missing path there, so the not-found log keeps filling. Read when the site is built. The CMS's own static builds never pass it, because the front door logs the 404s it serves itself; see [Hosting](../guides/hosting.md#static-mode-on-other-hosts) |
| `SITE_NAME` | `Sill` | Public site and organization name used in navigation, structured metadata, `llms.txt` and `AGENTS.md`, and for `%site%` in SEO title templates when a language has no site name. Set it on both `api` and `web`: the API's site check reads it to count title lengths as served |
| `SITE_DESCRIPTION` | empty | Optional one-paragraph `llms.txt` and `AGENTS.md` summary; empty falls back to the home page's SEO description |
| `SITE_LOGO_URL` | none | Optional absolute or site-relative organization logo URL used in structured metadata |
| `SITE_TWITTER` | none | Optional X (Twitter) handle for the site, with or without `@`, rendered as `twitter:site` |

`SITE_URL` is read once when each process starts. `/.well-known/ard.json` and `/.well-known/agent.json` use it for absolute URLs and are publicly cacheable for one hour, so changing `SITE_URL` requires a restart, and shared caches can keep the old origin for up to one hour.

The public front door forwards `/oauth/*` and `/.well-known/oauth-*` to `CMS_API_URL` so the OAuth endpoints advertised under `SITE_URL` are reachable. If a deployment puts another reverse proxy in front of the processes instead, it must preserve these paths, cookies, authorization headers, request bodies, and repeated `Set-Cookie` response headers when routing them to the API listener.

The renderer reads `SITE_URL`, `SITE_NAME`, `SITE_DESCRIPTION`, `SITE_LOGO_URL`, `SITE_NOINDEX`, `SITE_THEME`, `SITE_TWITTER` and `SITE_AI_*` both in server mode (the `web` service) and in static builds (run by the `api` service, which passes only an allow-list of exact names to the build). `docker-compose.yml` sets them once in `x-site-env` and gives that block to both services, so both modes render the same site.

### What the server fetches from `SITE_URL`

`SITE_URL` is operator configuration, and the API trusts it. For Settings → Agents, the API process itself requests fixed public files and published pages under `SITE_URL` (`GET /api/v1/admin/agents/reachability` and `/agents/preview`). It does not check where the address points, so a private or loopback `SITE_URL` is fetched too. Only set it to an address the API may reach. Nothing in a request to these routes can name another address.

If `SITE_URL` carries credentials (`https://user:password@staging.example.com`), these requests send them as HTTP Basic authentication, so the checks and previews work on a password-protected site. The routes never return or log the credentials. These requests also use the API process's `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` variables.

The readiness check (`POST /api/v1/admin/agent-readiness/run`) is stricter: with `APP_ENV=production` it refuses a `SITE_URL` that is or resolves to a private address, and one with credentials. With `APP_ENV=development` it fetches any private `SITE_URL`, so use `development` only on your own computer.

### Network access in configuration

`ADMIN_NETWORK_ACCESS_FILE` names a JSON or YAML file, and `ADMIN_NETWORK_ACCESS` holds the same document as text. JSON is read through the YAML parser, so either output of Terraform's `jsonencode` or `yamlencode` is accepted. The document is UTF-8 text of at most 256 KiB and exactly one document; anchors, aliases, merge keys and tags are refused (a lone `!` has no effect and is ignored), and so is a line break other than LF or CRLF. Unknown or duplicate keys, a missing or wrong `version`, a missing or wrong `mode`, wrong value types, an unreadable file and empty text stop startup. Errors normally name the line, and the network's position and name when the error belongs to one network.

```yaml
version: 1
mode: on
networks:
  - name: Office VPN
    range: 203.0.113.0/28
  - name: Build server
    range: 198.51.100.4
    use: tokens
```

`version` must be the number `1`. `mode` is `off`, `watch` or `on`; quote `on` and `off` or leave them unquoted, but the booleans `true` and `false` are refused. `networks` may be empty. Each network needs `name` and `range`; `use` is `all` or `tokens`, with `all` when absent. A network in the file has no `id`: the server derives a stable one from the normalized range and use. Normalizing widens an address with a prefix to its whole range: `10.1.2.3/8` becomes `10.0.0.0/8`. The same range width, network count and `TRUSTED_PROXIES` limits as an admin-saved rule apply, and validation errors stop startup.

An optional `gateway` mapping asks Sill to check the signed pass of Cloudflare Access or Google Identity-Aware Proxy. It has `mode` (`off`, `watch` or `on`), `provider` (`cloudflare_access` or `google_iap`), `team_domain` and `audience`. Mode `off` can stand alone. In `watch` or `on`, Cloudflare Access needs one lower-case team host name such as `team.cloudflareaccess.com` and its 64-character lower-case hexadecimal Application Audience tag; Google IAP needs no `team_domain` and needs an audience of `/projects/<number>/global/backendServices/<id>`, `/projects/<number>/apps/<id>` or `/projects/<number>/locations/<region>/services/<name>`, at most 512 characters. A pasted `https://` before the Cloudflare host name, and one slash after it, are accepted; the server stores the bare host name. An absent `gateway` means `off`.

```yaml
gateway:
  mode: on
  provider: cloudflare_access
  team_domain: team.cloudflareaccess.com
  audience: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
```

The example audience is documentation text, not a real tag.

A configured rule, its gateway included, replaces the stored rule as soon as the server starts. Set it on every server of the site: a server without it applies the stored rule, which may be `off`, and accepts changes to it. It is not read again and does not use the database, so changing the file or variable has no effect until a restart. The stored rule is not changed and applies again after the configuration is removed and the server restarts. While the configuration is present, reads report source `configuration`, configured networks have `last_used_at` null, and writes through the API answer `409` with `network_access_configured`. Mode `on` without an `all` network logs one startup warning because people cannot sign in through it.

`ADMIN_NETWORK_ACCESS=off` is the recovery setting, not a document. It wins over `ADMIN_NETWORK_ACCESS_FILE`, keeps the stored rule editable, and stops every network and sign-in gateway rule from being applied until the variable is removed and the server restarts.

## Database connections

Add these as query parameters to `DATABASE_URL`, for example `postgres://user:password@host:5432/cms?pool_max_conns=10&lock_timeout=5s`. The server and the `sill` CLI read them.

| Parameter | Default | Meaning |
|---|---|---|
| `pool_max_conns` | `20` | Most connections one process keeps open. Purge and event listeners, a running static build and a running backup each hold one for as long as they last, so a small pool leaves fewer for requests |
| `pool_max_conn_idle_time` | `5m` | How long an unused connection stays open |
| `pool_max_conn_lifetime_jitter` | `10m` | Random time added to a connection's one-hour lifetime, so the pool does not reconnect all at once |
| `lock_timeout` | `10s` | A statement that waits longer than this for a lock fails |
| `idle_in_transaction_session_timeout` | `60s` | PostgreSQL ends a session that leaves a transaction open without running a statement for this long |

A timeout set on the database role, on the database or in `postgresql.conf` also replaces Sill's default. There is no general statement timeout; only search queries have one.

The server applies migrations when it starts, with a 5-second `lock_timeout` unless you set your own. When several servers start together, one applies them while the others wait up to 5 minutes. A migration that can't get a table lock in time is rolled back, so queries waiting behind it can run, and is tried again. After 5 attempts the server exits with the error. A long-running query or an open transaction on the table is the usual cause; end it and start the server again.

Connect directly to PostgreSQL, or through a pooler in session mode. A pooler in transaction mode, such as PgBouncer with `pool_mode=transaction`, does not work: cache purges use `LISTEN`, and migrations, static builds and backups hold session advisory locks. Setting `default_query_exec_mode=exec` does not change that.

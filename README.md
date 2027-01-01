<div align="center">

# Sill

**A self-hosted, open-source CMS in the spirit of WordPress, rebuilt as one Go binary and an Astro front end.**

Publishing refreshes only the pages that changed, so there is no rebuild. No plugin code runs between visitors and the database.

[![Check](https://github.com/sillcms/sill/actions/workflows/check.yml/badge.svg?branch=main)](https://github.com/sillcms/sill/actions/workflows/check.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go 1.26](https://img.shields.io/badge/go-1.26-00ADD8.svg)](api/go.mod)
[![Astro](https://img.shields.io/badge/site-Astro-BC52EE.svg)](web/)

[Quick start](#quick-start) · [Why Sill](#why-sill) · [How it works](#how-it-works) · [Docs](#documentation) · [Roadmap](https://github.com/sillcms/sill/issues?q=is%3Aissue+is%3Aopen+label%3Aepic) · [Contributing](CONTRIBUTING.md)

</div>

> [!NOTE]
> Sill is in **early access**. The API, the front door, the public site and the core of the admin app work end to end and are covered by tests. The API can still change: notable changes are listed in [CHANGELOG.md](CHANGELOG.md), and breaking changes come with [upgrade notes](docs/api/upgrading.md). The project was called Go CMS until December 2026.

## Quick start

You need Go 1.26, [Bun](https://bun.sh/) and Docker.

```sh
cp .env.example .env
docker compose up -d            # PostgreSQL on :5442
cd api && go run ./cmd/sill user create --email you@example.com --name "You" --role administrator
cd api && go run ./cmd/server   # migrations, API, jobs and the public front door
cd web && bun install && set -a && . ../.env && set +a && bun run dev
```

`sill user create` prints a `cms_...` API token once; only its hash is stored. Open the site at [http://localhost:8080](http://localhost:8080) and call the admin API on `:8795` with `Authorization: Bearer cms_...`. The admin app is in [`admin/`](admin/README.md). For a production deployment, set `ADMIN_URL` to the admin app's public origin even without email: invite and password links point there, including links copied from the admin.

Or run the whole stack in containers:

```sh
docker compose --profile app up -d --build
```

For one small server, [the one-container guide](docs/guides/one-container.md) builds a single image that also contains PostgreSQL, the admin and the static-site build tools.

## Why Sill

**No rebuilds on publish.** A static site generator rebuilds pages when one changes. WordPress stacks plugins and caches to stay fast. In Sill the Go binary is the public front door, with a built-in page cache. Every page carries cache tags, and a publish purges only the tags it touched. Cached pages keep serving if the renderer is down.

**A small attack surface.** The Astro renderer and the admin API are not reachable from the internet. The front door serves only `GET` and `HEAD`, except the OAuth endpoints agents sign in with (`POST /oauth/authorize` and `/oauth/token`), which it forwards to the API. The renderer holds a read-only token, so a flaw in a theme cannot change content. Every admin call checks the caller's role and capabilities.

**Structured content, not serialized HTML.** Entry bodies are [Portable Text](https://www.portabletext.org/), structured JSON that becomes HTML only when a page renders. The same content can feed a web page, an email or another API.

**Languages in the core.** Every entry has a language and a translation group. URLs get a language prefix, pages get `hreflang` links, sitemaps and RSS feeds are split per language, and an editor sees which translations are out of date. No translation plugin is needed.

**Built for agents.** An [MCP server](docs/guides/mcp.md) exposes the content tools to Claude Code, Codex and other clients, authenticated with a per-user API token. Agents can also sign in to the admin API with OAuth 2.1 and PKCE, scoped to CMS capabilities. The site publishes an API catalog, OpenAPI documents and an agent card, and the repository carries [agent skills](skills/README.md) for building and reviewing the CMS itself.

**Self-hosted, on any host.** Sill is free, open-source software that you run on your own server, the way you run WordPress from wordpress.org. There is no hosted Sill service and no paid plan. Sill needs PostgreSQL and a container host; the [hosting guide](docs/guides/hosting.md) recommends Railway, a Hetzner server or any Docker host, but you choose and run the host yourself. Storage, cache and publishing sit behind drivers, so moving hosts means changing settings, not code.

## How it works

```text
visitor ──▶ Go front door :8080 ──(cache miss)──▶ Astro renderer :4321 (private)
              │ redirects, page cache,                │ reads the public API
              │ stale-if-error, media                 ▼
              │                                  Go API :8795 (private)
              │◀──── purge by tag (LISTEN/NOTIFY) ────┤ admin and public JSON, MCP
                                                      ▼
                                                 PostgreSQL + River jobs
```

1. An editor saves or publishes through the admin app, the API or MCP.
2. In the same database transaction, the API records which cache tags the change affects (`entry:<id>`, `list:post:en`, and so on) and queues one debounced job.
3. In live mode the job purges those tags from the page cache on every API instance. In static mode it rebuilds the site. Either mode can also call a webhook for an external export or a CDN.
4. The next visitor to an affected page gets a fresh render; every other page stays cached.

`SITE_RENDER_MODE=static` builds the same Astro site with `OUTPUT=static` and serves it as plain files, for hosts that only serve files. [ADR 0001](docs/adr/0001-host-agnostic-rendering-and-cache.md) explains the design.

## Features

| Area | What you get |
| --- | --- |
| **Content** | Posts and pages in many languages, Portable Text bodies, drafts with autosave, scheduled publishing and scheduled changes to live entries, revisions with restore, categories and tags, nested menus per language, full-text search per language |
| **Admin** | React admin app with session sign-in, an entries list with filters and a block editor |
| **Users and security** | Administrator, editor, author and contributor roles with WordPress-style capabilities, and roles you make yourself; argon2id passwords with an optional breach check; two-step verification with recovery codes, enforceable per role (API only, and off until `TWO_FACTOR_ENABLED=true`); single sign-on with Google or any OpenID Connect provider (`OIDC_ISSUER_URL`), with allowed email domains, a default role for new users or invite-only; session list and revoke with idle and absolute timeouts; per-user API tokens stored hashed; in-app notifications with email over SMTP, per-event opt-out and quiet hours (`MAIL_DRIVER`) |
| **SEO** | Per-language sitemaps with `hreflang`, canonical URLs, Open Graph and Twitter cards, SEO per category and tag, RSS per language, managed redirects (301, 302, 307, 410, 451) with patterns, automatic 301s when a URL changes, and a 404 log with redirect suggestions |
| **Delivery** | Page cache with purge by tag, ETags and stale-if-error; pluggable publishers (`cache`, `webhook`, `static`); outgoing webhooks; readiness checks and cache and render metrics |
| **Media** | Uploads with size limits and metadata stripping for JPEG, PNG and WebP (GIF, AVIF and PDF are stored as uploaded), local or S3-compatible storage, translatable alt text and captions |
| **Themes** | `starter`, `business` and `twentytwentyfive`, chosen in the admin with an accent colour and logo and a preview before you save, light and dark, WCAG AA contrast in both modes, WordPress-style template resolution (`page-about.astro`, `category-news.astro`) |
| **Agents** | MCP server with per-user API tokens, OAuth 2.1 sign-in for the admin API, OpenAPI and API catalog discovery, problem-detail errors, cursor paging and idempotency keys |
| **Observability tools** | Structured JSON logs on stdout; logs and metrics sent over OpenTelemetry to the service you already use, connected in the admin or by environment variables; steps for Grafana Cloud, groundcover, Datadog, Splunk, Better Stack and any other OpenTelemetry service, some through a collector; a status that shows whether the data arrives; a Grafana dashboard and Prometheus alert rules. See [the guide](docs/guides/monitoring-services.md) |
| **Operations** | Docker and Railway deploy guides, database backups with a restore drill, the `sill` CLI for users and JSON Lines import and export |

Coming next: plugins, one table per content type, WPML and Rank Math import, and more admin screens. See the [roadmap](https://github.com/sillcms/sill/issues?q=is%3Aissue+is%3Aopen+label%3Aepic).

## Themes

An administrator picks the theme and its options in Settings → Theme; see [Themes](docs/guides/themes.md). Until then `SITE_THEME` decides. The default, and the fallback, is `starter`.

The AI usage policy defaults come from `SITE_AI_SEARCH`, `SITE_AI_INPUT` and `SITE_AI_TRAIN`. An empty value takes its default. Any other value must be exactly `yes` or `no`; the API and the site refuse to start on a value such as `true`. Settings → Agents can override each one.

| Theme | For |
| --- | --- |
| `starter` | A clean blog or small site, and the reference for new themes |
| `business` | A company site with a hero, services and contact sections, plus a blog |
| `twentytwentyfive` | A blog that looks like WordPress's Twenty Twenty-Five |

Every theme exports `meta`, `tokens`, `Layout`, `Entry`, `List`, `Search` and `NotFound`, and the type checks reject a theme that omits one. `options` lists what an administrator can set. Templates resolve WordPress-style: a slug-specific file first, then a type-specific file, then the generic template. A theme overrides one page or archive with a file such as `page-about.astro`, without touching routes. Pages use view transitions, speculation rules and container queries, and the dark-mode toggle remembers the reader's choice.

## Portable platforms

| Layer | Today | Planned or swappable |
| --- | --- | --- |
| Database | PostgreSQL 17 | any managed PostgreSQL |
| Page cache | in-memory LRU per instance, purged over PostgreSQL LISTEN/NOTIFY | Redis or Valkey for a shared cache |
| Media storage | local filesystem or S3-compatible | |
| Publishing | page-cache purge, static build, signed webhook | CDN purge by tag or by URL |
| Hosting | Docker Compose, Railway, Hetzner | any container host |

## The `sill` CLI

The CLI works directly on the configured database. Its old name still works for one release: `go run ./cmd/cms` prints a notice and runs the same command.

```sh
cd api
go run ./cmd/sill users list
go run ./cmd/sill user set-role editor@example.com editor
go run ./cmd/sill user reset-link --admin-url http://localhost:5173 person@example.com
go run ./cmd/sill entries export --lang en > entries.jsonl
go run ./cmd/sill entries import --dry-run entries.jsonl
go run ./cmd/sill users import wp-users.json
go run ./cmd/sill wordpress scan --table-prefix wp_
go run ./cmd/sill wordpress import <scan-run-id>
```

<details>
<summary>Import and export details</summary>

`entries export` writes one JSON object per line, with the fields the admin API returns, ordered by entry ID so that edits made while it runs never skip or repeat an entry. `entries import` reads the same format. It creates new entries with new IDs and no author, and keeps each entry's type, language, slug, translation group, title, body, SEO fields, excerpt, cover image, status, `published_at`, `publish_at` and custom fields. A reference to an entry in the same file follows it to its new ID. A cover whose media item is not in this site's library is left out, as is an optional custom field link to a file or entry the site does not have, and the import lists them on stderr. Each line names its admin-only field values in `admin_only_fields`, and a site where such a field is public refuses the file. The whole file imports in one transaction: if any line fails, nothing is written. Each imported published entry sends an `entry.published` outgoing webhook, as publishing from the admin does; the CLI reads `SITE_URL` for the webhook's entry URL. `--dry-run` validates without writing and reports the first error with its line number. Exit code `0` means success, `1` failure and `2` a usage error.

`entries import --bundle <directory-or-zip>` imports a JSON export made with `include_media`, either as the downloaded zip or extracted into a directory. Before the first write it checks every file against `manifest.json` (size and SHA-256), refuses unlisted files and unsafe paths, checks `entries.jsonl` as a dry run, and puts every media file through the same type, size and image metadata checks as an upload; the type in `media.jsonl` is not trusted. Media keep their IDs and storage keys when those are free. When one belongs to the same file already in the library, the import uses the existing media item and rewrites covers, media fields and body, card, hero, logo and SEO references to it, including absolute http(s) links with the exporting site's host name and port (a port left out counts as 80 for http and 443 for https); links to other hosts or ports stay as they are. Different content under the same ID or key stops the import. Media alt text and captions have no language of their own in a bundle, so a bundle that carries any is refused by a site with another default language than the exporting site, and when its `manifest.json` does not name that language. One bundle import runs at a time per site. Entries and media already imported unchanged are skipped, so running the same import twice writes nothing the second time. `--dry-run` validates the bundle without writing.

`wordpress scan` reads a WordPress MySQL or MariaDB database directly — one read-only transaction, address and password only in the `WORDPRESS_DATABASE_URL` environment variable — and queues the same scan the WXR upload runs, so `wordpress import` and the admin import routes migrate a site without an export file. `--table-prefix` defaults to `wp_`. Use a database user with only the `SELECT` privilege.

`users import` brings WordPress accounts over with their passwords when their hashes are within Sill's cost bounds. Export them on the WordPress server with `wp user list --fields=user_login,user_email,display_name,user_pass,roles --format=json > wp-users.json`. Each such user keeps their WordPress password: Sill checks both the phpass hashes of older WordPress versions and the `$wp$` bcrypt hashes of WordPress 6.8 and later, and replaces the hash with its own argon2id hash the first time the user signs in. A bcrypt hash above cost 12 is not stored; that user is imported without a password and listed on stderr as needing a password reset. A user with several roles gets the most capable one; users with no Sill role, such as subscribers, and emails that already have an account are skipped and listed on stderr, so the import can be run again. The file imports in one transaction.

</details>

The API listener answers two probes. `GET /healthz` only proves the process is answering, so use it to restart a stuck process. `GET /readyz` pings PostgreSQL with a one-second timeout, so use it to decide whether a load balancer may send traffic.

## Documentation

| Document | Covers |
| --- | --- |
| [API reference](docs/reference/api.md) | Admin routes, roles and tokens |
| [Public API](docs/reference/public-api.md) | The read API the site and other clients use |
| [Configuration](docs/reference/configuration.md) | Environment variables |
| [Admin app](docs/guides/admin.md) | Return path after sign-in, route errors, reload after a deploy, viewing as another user |
| [Secure sign-in and the admin](docs/guides/secure-the-admin.md) | What to turn on for sign-in, and how to keep the admin behind a VPN or a company gateway |
| [Entries list](docs/guides/entries.md) | Columns, saved views, sharing, the default view and Markdown files |
| [Themes](docs/guides/themes.md) | Choosing a theme and its options, the preview, and declaring options in a theme |
| [Define a content type](docs/guides/content-types.md) | Content types and fields declared in Go, and the manifest clients read |
| [Connect agents over MCP](docs/guides/mcp.md) | Claude Code, Codex and other MCP clients |
| [Caching and publishing](docs/guides/caching-and-publishing.md) | Front door, cache tags, publishers, redirects |
| [Media storage](docs/guides/media-storage.md) | Local, S3, R2, CORS and migration |
| [Email](docs/guides/email.md) | Sender, DNS check, which notifications send mail, tests and failed mail |
| [Observability tools](docs/guides/monitoring-services.md) | Sending logs and metrics to Grafana Cloud, groundcover, Datadog, Splunk, Better Stack or a collector, with a dashboard and alerts |
| [Webhooks](docs/guides/webhooks.md) | Outgoing webhooks for publish, update, unpublish and delete |
| [Backups](docs/guides/backups.md) | Database dumps, media backups and the restore drill |
| [Hosting](docs/guides/hosting.md), [Docker](docs/guides/deploy-docker.md), [Railway](docs/guides/deploy-railway.md) | Recommended hosts, and how to deploy Sill on your own server |
| [API upgrade notes](docs/api/upgrading.md) | Breaking API changes and migration steps |

## Development

```sh
scripts/check.sh    # gofmt, go vet, Go tests, web type check and tests
```

The check needs PostgreSQL from `docker compose up -d`. Database tests skip when `TEST_DATABASE_URL` is unset; the script creates a test database per checkout. Its Go tests (`scripts/go-test.sh`) run up to 4 packages at once in CI and 2 elsewhere, each on a database of its own; `TEST_PACKAGES=1` runs them one at a time. Run other Go commands one package at a time (`go test -p 1`, `go vet -p 1`).

Outgoing webhooks only reach public addresses. To test them against a receiver on your own machine, set `WEBHOOK_ALLOW_PRIVATE_ADDRESSES=true` with `APP_ENV=development` in `.env`. It is off by default, and the server refuses to start with it on in production.

Read [AGENTS.md](AGENTS.md) before changing code: it holds the rules for people and coding agents alike. [CONTRIBUTING.md](CONTRIBUTING.md) covers issues, branches, pull requests and who merges.

```text
api/
  cmd/server/     API, jobs and the public front door in one binary
  cmd/sill/       CLI for users, entries and imports (cmd/cms is its old name, kept for one release)
  internal/       content, auth, media, terms, menus, redirects, sitecache, deploy, httpapi, ...
admin/            React admin app
web/              Astro site: pages, themes and shared components
skills/           agent skills for building and reviewing the CMS
acceptance/       UX acceptance journeys
docs/             reference, guides, ADRs and task specs
scripts/          check and maintenance scripts
```

## License

MIT, see [LICENSE](LICENSE). Some agent skills in `skills/` adapt third-party material; each one's `NOTICE.md` names its source and license.

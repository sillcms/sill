# Go CMS

A content management system with a Go API and an [Astro](https://astro.build/) front end. It keeps the ideas that made WordPress popular (familiar roles, posts and pages, translations, SEO, redirects) and rebuilds them as one Go binary and a private Astro renderer. A publish refreshes only the pages it changed, so there is no site rebuild and no plugin layer between visitors and the database.

## Get started

You need Go 1.26, [Bun](https://bun.sh/) and Docker.

```sh
cp .env.example .env
docker compose up -d            # PostgreSQL on :5442
cd api && go run ./cmd/cms user create --email you@example.com --name "You" --role administrator
cd api && go run ./cmd/server   # migrations, API, jobs and the public front door
cd web && bun install && set -a && . ../.env && set +a && bun run dev
```

`cms user create` prints a `cms_...` API token once; only its hash is stored. Open the site at [http://localhost:8080](http://localhost:8080) and call the admin API on `:8795` with `Authorization: Bearer cms_...`.

## CMS CLI

The `cms` command operates directly on the configured database. Besides `user create` and `user reset-link`, it can list users and change a role:

```sh
cd api
go run ./cmd/cms users list
go run ./cmd/cms user set-role editor@example.com editor
```

Entry commands list, export and import posts and pages:

```sh
go run ./cmd/cms entries list --type post --lang en --status published --limit 20
go run ./cmd/cms entries export --lang en > entries.jsonl
go run ./cmd/cms entries import --dry-run entries.jsonl
go run ./cmd/cms entries import entries.jsonl
```

`entries export` writes one JSON object per line with the fields the admin API returns. `entries import` reads the same JSON Lines format, creates new entries with new IDs and no author, and keeps their type, language, slug, translation group, title, body, SEO fields, status, `published_at` and `publish_at`. The whole file imports in one transaction: when any line fails, no entries are written. `--dry-run` validates the file without writing and reports the first error with its line number. Every command prints usage when its arguments are wrong; exit code `0` means success, `1` failure and `2` a usage error.

The API listener exposes two probe endpoints. `GET /healthz` is a liveness probe: it only proves the process is answering and never touches the database. `GET /readyz` is a readiness probe: it pings PostgreSQL with a one-second timeout and answers `200` only when the database is reachable. The front door answers `/readyz` without caching it. Use `/healthz` to restart a stuck process and `/readyz` to decide whether a load balancer may send traffic to it.

Or run the whole stack in containers:

```sh
docker compose --profile app up -d --build
```

## Themes

The site ships with two themes, each with its own layouts, components and light/dark tokens. `starter` is a clean, minimal blog or site and the reference for other themes; `business` is a company site with a hero, services and contact sections plus a blog. Choose one with `SITE_THEME`; the default and fallback is `starter`.

Every theme exports `meta`, `tokens`, `Layout`, `Entry`, `List`, `Search` and `NotFound`; the type checks reject a theme that omits one. Theme templates then resolve in WordPress-style order: a slug-specific file first, then a type-specific file, then the generic template. A theme can therefore override one page or term archive with a file such as `page-about.astro` or `category-news.astro` without changing the route.

Every theme passes a WCAG AA contrast test in both modes. Pages use view transitions, speculation rules for faster next-page loads, container queries and a dark-mode toggle that remembers the reader's choice.

## Why this CMS?

**No rebuilds on publish.** Static site generators rebuild every page when one changes; WordPress layers plugins and caches to stay fast. Here the Go binary is the public front door with a built-in page cache. Every page carries cache tags, and a publish purges only the tags it touched, within seconds. Visitors get cached pages in about a millisecond, and cached pages stay up if the renderer is down.

**A smaller attack surface.** The Astro renderer and the admin API are not reachable from the internet; the front door only serves `GET` and `HEAD`. The renderer holds a read-only token, so a flaw in a theme cannot change content. Roles and capabilities are checked on every admin call.

**Structured content, not serialized HTML.** Entry bodies are [Portable Text](https://www.portabletext.org/), structured JSON that renders to HTML only at the edge of the system. The same content can feed a web page, an email or another API.

**Languages in the core.** Every entry has a language and a translation group. URLs get a language prefix, pages get `hreflang` links, and sitemaps are split per language, without a translation plugin.

**Runs anywhere.** The API needs PostgreSQL and a container host: Railway, a Hetzner server or any Docker host. Storage, cache and publishing sit behind drivers, so moving hosts means changing settings, not code.

**Built for agents.** The repository carries [agent skills](skills/README.md) for reviewing changes, writing docs and checking the site in a browser, and every feature is built from a written spec by coding agents under the same checks people use.

## How it works

In live mode:

```text
visitor ──▶ Go front door :8080 ──(cache miss)──▶ Astro renderer :4321 (private)
              │ redirects, page cache,                │ reads the public API
              │ stale-if-error, media                 ▼
              │                                  Go API :8795 (private)
              │◀──── purge by tag (LISTEN/NOTIFY) ────┤ admin and public JSON
                                                      ▼
                                                 PostgreSQL + River jobs
```

1. An editor saves or publishes through the admin API.
2. In the same database transaction the API records which cache tags the change affects (`entry:<id>`, `list:post:en`, and so on) and queues one debounced job.
3. In live mode the job purges those tags from the page cache on every API instance; in static mode it rebuilds the site. Either mode can also call a webhook for an external export or a CDN.
4. In live mode the next visitor to an affected page gets a fresh render and every other page stays cached; in static mode the front door serves the new build after `current` switches.

`SITE_RENDER_MODE=static` builds the same Astro site with `OUTPUT=static` and serves it as plain files for hosts that only serve files.

`MCP_PUBLIC_URL` is the public URL of the MCP endpoint, e.g. `https://cms.example.com/mcp`. Empty: the site publishes no MCP discovery files.

## Features

**Content**: posts and pages in many languages, categories and tags, nested navigation menus per language, Portable Text bodies, SEO fields, drafts, scheduled publishing, revision history with restore, media uploads.

**Users**: administrator, editor, author and contributor roles with WordPress-style capabilities; argon2id passwords with a configurable length and breach-check policy; per-user API tokens, stored hashed.

**SEO**: per-language sitemaps with `hreflang`, `robots.txt`, canonical URLs, breadcrumbs, managed redirects (301, 302, 307, 410, 451), automatic 301s when a published URL changes, and a not-found log.

**Delivery**: a front door with a page cache, purge by tag, ETags, stale-if-error, and pluggable publishers (`cache`, `webhook`, `static`).

**Agents**: [agent skills](skills/README.md), task specs in [`docs/specs/`](docs/specs/), and UX acceptance journeys in [`acceptance/`](acceptance/).

The admin app, an MCP server, plugins and the WordPress importer are on the [roadmap](https://github.com/itaides/go-cms/issues?q=is%3Aissue+label%3Aepic).

## Portable platforms

| Layer | Today | Planned or swappable |
| --- | --- | --- |
| Database | PostgreSQL 17 | any managed PostgreSQL |
| Page cache | in-memory LRU per instance, purged over PostgreSQL LISTEN/NOTIFY | Redis or Valkey for a shared cache |
| Media storage | local filesystem | S3-compatible storage |
| Publishing | page-cache purge, static build, signed webhook | CDN purge by tag |
| Hosting | Docker Compose, Railway, Hetzner | any container host |

## Status

The CMS is **early and not ready for production**. The API, the front door and the site work end to end and are covered by tests, but there is no admin app yet and the API may change without notice. Progress is tracked as [epics and issues](https://github.com/itaides/go-cms/issues).

## Development

```sh
scripts/check.sh    # gofmt, go vet, Go tests, web type check and tests
```

The check needs PostgreSQL from `docker compose up -d`. Database tests skip when `TEST_DATABASE_URL` is unset; the check script creates a test database per checkout. Run Go builds one package at a time (`go test -p 1`, `go vet -p 1`).

Run `scripts/agent-readiness.sh` separately against the compose application stack to update the [agent readiness report](docs/agent-readiness/README.md).

Read [AGENTS.md](AGENTS.md) before changing code; it holds the rules for people and coding agents alike. [CONTRIBUTING.md](CONTRIBUTING.md) covers issues, branches, pull requests and who merges.

| Document | Covers |
| --- | --- |
| [API reference](docs/reference/api.md) | Routes, roles and tokens |
| [API upgrade notes](docs/api/upgrading.md) | Breaking API changes and migration steps |
| [Configuration](docs/reference/configuration.md) | Environment variables |
| [Caching and publishing](docs/guides/caching-and-publishing.md) | Front door, cache tags, publishers, redirects |
| [Media storage](docs/guides/media-storage.md) | Local, S3, R2, CORS and migration |
| [Backups](docs/guides/backups.md) | Database dumps, media backups, restore and the restore drill |
| [Webhooks](docs/guides/webhooks.md) | Outgoing webhooks for publish, update, unpublish and delete |
| [Hosting](docs/guides/hosting.md) | Docker, Railway and Hetzner |
| [ADR 0001](docs/adr/0001-host-agnostic-rendering-and-cache.md) | Why rendering and caching work this way |

## Repository structure

```text
api/
  cmd/server/     API, jobs and the public front door in one binary
  cmd/cms/        CLI for users, entries and imports
  internal/       content, auth, redirects, terms, menus, media, scheduler, sitecache, deploy, httpapi
web/              Astro site: pages, themes and shared components
skills/           agent skills, adapted from EmDash
acceptance/       UX acceptance journeys and tester instructions
docs/             reference, guides, ADRs and task specs
scripts/          check script
```

## License

MIT, see [LICENSE](LICENSE). Some agent skills in `skills/` adapt third-party material; each one's `NOTICE.md` names its source and license.

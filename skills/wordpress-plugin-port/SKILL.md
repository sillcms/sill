---
name: wordpress-plugin-port
description: >-
  Place WordPress plugin behavior in this CMS's content model, Go API, River jobs, Astro components,
  or a future sandboxed plugin. Do NOT use for porting a WordPress theme (wordpress-theme-port) or
  ordinary public-site feature work unrelated to plugin behavior (building-cms-site).
---

# Port a WordPress plugin

Preserve user-visible behavior and data without translating PHP hooks line by line. This CMS has no plugin runtime yet. Assign each responsibility to a shipped native boundary or record it in the **Plugins** epic for a future sandboxed extension.

Load [building-cms-site](../building-cms-site/SKILL.md) when the port changes public rendering, content reads, URLs, or cache tags. Use [wordpress-theme-port](../wordpress-theme-port/SKILL.md) when the task is primarily visual.

## Understand the source

Inspect installation and uninstall behavior, database tables and options, hooks, REST routes, cron events, admin screens, editor controls, shortcodes or blocks, frontend output, permissions, external services, and license notices. Record separately:

- user-visible behavior and required configuration;
- reads, writes, publication effects, and trust boundaries;
- scheduled work, retries, deduplication, and failure handling;
- frontend and administration interactions;
- production import, reconciliation, rollback, and uninstall needs.

Report missing source or unclear behavior instead of inventing an equivalent.

## Assign each responsibility

| WordPress responsibility | Current CMS destination |
| --- | --- |
| Existing post/page title, body, SEO, language, status, or translation | Existing `content` store and API |
| Custom post type, taxonomy, arbitrary metadata | Not built; **Content features** epic |
| Site option or user-configurable plugin setting | Not built; **Content features** or **Plugins** epic according to ownership |
| Authenticated REST endpoint or administration workflow | Go Fiber API module with existing auth roles and ownership checks |
| Plugin-owned relational data | New forward-only migration and focused Go store/module when native implementation is explicitly in scope |
| Scheduled or durable asynchronous work | Idempotent River job; the scheduler and deploy publisher are current examples |
| Public presentation | Astro route or component using the public read API |
| Browser-only interaction | Scoped client script or frontend component |
| Upload or media metadata | Existing media module when its ownership and MIME constraints fit |
| Redirect management | Existing redirects module |
| Shortcode or block presentation | One-time content conversion or trusted Portable Text renderer for a known shape |
| Search, comments, widgets, menus, or terms | Not built; **Content features** epic |
| Portable third-party extension | Future sandboxed plugin; **Plugins** epic |

Do not reach into existing tables from an unrelated handler, expose an internal route as a plugin API, or claim that a planned extension point exists. A plugin whose only behavior is fixed public presentation may require only an Astro component.

## Design native behavior

For an explicitly scoped native implementation:

- keep Fiber handlers thin and return errors to the shared error handler;
- put SQL in the owning store, use `$n` values, clamp list limits, and filter content by language;
- add a new, restartable migration for new tables and index every foreign key;
- enforce role, ownership, and capability checks on the server;
- make River jobs retry-safe and deduplicate work when duplicate delivery changes the result;
- keep the public visitor path free of avoidable database queries;
- call the deploy notifier inside the transaction for every write that can change public output.

## Plan data movement

Map WordPress post IDs, slugs, locales, authors, statuses, revisions, dates, terms, media, options, and plugin records to explicit destinations. Preserve relationships and source IDs needed for reconciliation or redirects. Distinguish a one-time import from continuing synchronization.

Make the importer restartable. Define its stable identity key, duplicate behavior, batching, error checkpoint, retry behavior, and dry-run or rollback strategy. Parameterize SQL and validate remote data before storing it. State data that cannot be represented without a product decision.

Fixtures can initialize a disposable test site; they are not a production backup or synchronization mechanism. The repository has no general seed format.

## Verify equivalent behavior

Test through the boundaries users and workers exercise:

- transformation and database assertions for imported data;
- API authentication, authorization, validation, and safe error responses;
- duplicate delivery, restart, retry, and partial-failure behavior for jobs and importers;
- rendered frontend and administration journeys;
- cache tags emitted by pages and purged by writes;
- expected behavior when an external service is slow, unavailable, or returns invalid data.

Compare observable behavior, not internal WordPress structure. Document deliberate differences, unsupported features, and license obligations for reused code or assets.

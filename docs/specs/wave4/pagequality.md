# Page quality for agents (#99, builds on #40)

Lane: Codex. Checks: `json-ld`, `page-html-quality`, `freshness-signals`, `metadata-completeness`, `ax-document-structure`, `schema-type-breadth`, `org-schema-completeness`, `sitemap-lastmod`, `agent-friendly-404`.

## Build

- `web/src/components/Seo.astro`: emit one JSON-LD `@graph` with `WebSite` (with `inLanguage`), `Organization` (name `SITE_NAME`, url, logo `SITE_LOGO_URL` when set; new optional env vars), the existing `BlogPosting`/`WebPage` (now with `author` name, `image` from `seo.og_image`, `mainEntityOfPage`) and `BreadcrumbList`. Keep `datePublished`/`dateModified`. Add `og:type`, `og:url`, `og:image` when set, and `article:published_time`/`article:modified_time` for posts.
- Layout: make sure every page has one `<main>`, a `<nav>` for site navigation, a single `<h1>` and no skipped heading levels in the templates (content headings start at `h2`).
- Sitemaps: each `<url>` gets `<lastmod>` from `updated_at`.
- `404.astro`: a real explanation, links to home, the blog and the sitemap, `<meta name="robots" content="noindex">`, served with status 404 in both modes.
- `Last-Modified` header on entry pages from `updated_at`.
- Unit tests for the JSON-LD builder (move it into `web/src/lib/jsonld.ts`) and the sitemap `lastmod`.

## Out of scope

Markdown mirrors (task `markdown`), `robots.txt` (task `aipolicy`). Do not edit `api/`.

## Done when

The checks above pass against a local stack, unit tests cover the graph, and `scripts/check.sh` passes.

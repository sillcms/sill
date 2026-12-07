# Markdown for agents (#97)

Lane: Devin. Agent-readiness checks to turn green: `markdown-negotiation`, `markdown-mirror`, `markdown-link-rel`, `markdown-frontmatter`.

## Goal

Every published entry page has a markdown version, served two ways and identical in live and static mode.

## Build

1. `web/src/lib/markdown.ts` (new): render a Portable Text body to CommonMark. Cover every block type `web/src/lib/portabletext.ts` renders (headings, paragraphs, lists including nesting, marks: strong, em, code, links; code blocks; images with alt text). Unknown blocks are skipped, never emitted raw. Escape markdown-significant characters in text. Prefix YAML frontmatter: `title`, `description` (when set), `lang`, `canonical`, `date` (published_at), `updated` (updated_at). Unit tests in `web/src/lib/markdown.test.ts`.
2. A mirror route (new file) so `<entry path>.md` returns the markdown for that entry, for example `/blog/hello/` → `/blog/hello.md`, `/about/` → `/about.md`, home `/` → `/index.md`, with the language prefix kept (`/de/blog/hallo.md`). Content type `text/markdown; charset=utf-8`, the same `X-Cache-Tags` as the HTML page, 404 for anything that is not a published entry. Include the mirrors in `getStaticPaths` so `OUTPUT=static` writes the `.md` files. If an Astro rest route with a `.md` suffix does not work, use one endpoint route and say which in your report.
3. Front door content negotiation in `api/internal/sitecache/frontdoor.go` (smallest edit, new helpers in a new file `sitecache/markdown.go`): a GET for an HTML path with `Accept` preferring `text/markdown` over `text/html` is served from the mirror URL instead. The page cache keys the two representations separately. Every HTML or markdown response for an entry path carries `Vary: Accept` and a `Link: <mirror URL>; rel="alternate"; type="text/markdown"` header. Requests without a markdown preference behave exactly as before. Go tests in `sitecache/markdown_test.go` against a fake origin: negotiation, separate cache entries, headers, and that `Accept: */*` still gets HTML.

## Out of scope

`llms.txt` and `sitemap.md` (task `llms`, which builds on `web/src/lib/markdown.ts`). Do not change `Seo.astro`.

## Done when

`curl -H 'Accept: text/markdown' localhost:8080/blog/<slug>/` returns markdown with frontmatter, `/blog/<slug>.md` returns the same, the HTML response has the `Link` and `Vary` headers, `OUTPUT=static bun run build` writes the `.md` files, and `scripts/check.sh` passes.

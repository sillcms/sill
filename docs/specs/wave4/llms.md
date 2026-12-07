# llms.txt, llms-full.txt and sitemap.md (#98)

Lane: Codex. Runs after task `markdown` lands; build on `web/src/lib/markdown.ts`. Checks: `llms-txt`, `llms-full-txt`, `llms-quality`, `sitemap-md`.

## Build (new route files under `web/src/pages/`, logic in `web/src/lib/llms.ts` with unit tests)

- `/llms.txt`: an H1 with the site name, a one-paragraph `>` summary (`SITE_DESCRIPTION`, new optional env var; fall back to the home page's SEO description), then one `## <Language name>` section per active language listing published pages and the newest 50 posts as `- [Title](absolute .md mirror URL): description`.
- `/llms-full.txt`: every published entry's markdown, default language first, separated by `---`, capped at 5 MB (stop at the last whole entry and add a final line saying it was cut).
- `/sitemap.md`: a markdown list of every published entry URL per language.
- `text/plain; charset=utf-8` for the two `.txt` files, `text/markdown; charset=utf-8` for `sitemap.md`. Cache tags: `site` plus `list:post:<lang>` and `list:page:<lang>` for every language included.
- Add all three to the static build, and add `Sitemap`-style hints: a `Link: </llms.txt>; rel="describedby"` is not needed; do not edit `robots.txt` (task `aipolicy` owns it).

## Done when

The three URLs work in server and static mode, unit tests cover the formats and the 5 MB cap, and `scripts/check.sh` passes.

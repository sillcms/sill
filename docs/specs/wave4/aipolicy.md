# AI usage policy (#96)

Lane: Codex. Checks: `content-signal`, `ai-bot-rules`, `x-robots-tag`, `bot-policy-matrix`, `robots-ai-policy-quality`, `tdmrep`.

## Build

- `web/src/lib/aipolicy.ts` (new, with unit tests): read the policy from env, with defaults that allow search and AI answers but not training:
  - `SITE_AI_SEARCH` (default `yes`), `SITE_AI_INPUT` (default `yes`), `SITE_AI_TRAIN` (default `no`); any other value than `yes`/`no` is a startup error in the renderer.
  - A fixed, documented list of AI crawler user agents grouped by purpose (training crawlers such as GPTBot, ClaudeBot, Google-Extended, CCBot, Applebot-Extended, Bytespider, Meta-ExternalAgent; search/answer crawlers such as OAI-SearchBot, Claude-SearchBot, PerplexityBot; user-triggered agents such as ChatGPT-User, Claude-User, Perplexity-User). Check the current names against each vendor's documentation and cite the source URL next to each entry.
- `web/src/pages/robots.txt.ts`: keep `SITE_NOINDEX` behavior; otherwise emit a `Content-Signal: search=…, ai-input=…, ai-train=…` line under `User-agent: *`, per-crawler groups that `Disallow: /` the crawlers whose purpose is switched off, and the `Sitemap` line.
- Response headers through Astro middleware (`web/src/middleware.ts`, new): every HTML and markdown response carries `Content-Signal: search=…, ai-input=…, ai-train=…` matching the settings. Do **not** send restrictive `X-Robots-Tag` values (`noai`, `noimageai`, `noindex`, bot-scoped directives) for the AI policy: agents read them as "do not use this page at all", which the scanner fails. Training opt-out is expressed by Content-Signal, the crawler groups in `robots.txt` and `tdmrep.json`. The only `X-Robots-Tag` sent is `noindex, nofollow` when `SITE_NOINDEX=1`. In static mode write a `_headers` file with the same headers for hosts that read it.
- `/.well-known/tdmrep.json` (TDM Reservation Protocol): reserve text-and-data-mining rights when `SITE_AI_TRAIN=no`.
- Document the variables in `docs/reference/configuration.md` and a short section in `docs/guides/caching-and-publishing.md` or a new `docs/guides/ai-policy.md`.

## Done when

`robots.txt`, headers and `tdmrep.json` match the three settings in server and static mode, unit tests cover each combination, and `scripts/check.sh` passes.

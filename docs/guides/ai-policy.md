# Control AI use of public content

Configure how automated AI services may use the public site. The renderer applies one policy consistently to `robots.txt`, HTML and Markdown response headers, static-host headers, and the TDM Reservation Protocol endpoint.

## Choose the allowed uses

Set each policy variable to `yes` or `no`:

- `SITE_AI_SEARCH` controls search use. It is published as `search=` in Content-Signal, which covers ordinary search indexing as well as AI search, so `no` asks every compliant search engine, Google included, not to use the pages for search. It also blocks the AI search crawlers listed in `web/src/lib/aipolicy.ts`.
- `SITE_AI_INPUT` controls agents that fetch a page for a user's request.
- `SITE_AI_TRAIN` controls crawlers that collect content for model training.

The defaults allow AI search and user-requested access while reserving training use. An unset or empty variable takes its default. The server-mode renderer exits at startup (`node start.mjs`) on any other value than `yes` or `no`; a static build fails.

For example, this policy keeps the defaults explicit:

```dotenv title=".env"
SITE_AI_SEARCH=yes
SITE_AI_INPUT=yes
SITE_AI_TRAIN=no
```

## Published signals

The renderer publishes the selected policy in these forms:

- `/robots.txt` includes a `Content-Signal` directive and blocks each crawler whose purpose is disabled.
- HTML and Markdown responses include the same `Content-Signal` value.
- Static builds write `dist/_headers` for hosts that apply that file. It sets `Content-Signal` on every file, including CSS, scripts and images, while server mode sends it only on HTML and Markdown; crawlers ignore it on assets.
- `/.well-known/tdmrep.json` reserves text-and-data-mining rights when `SITE_AI_TRAIN=no` and releases the reservation when it is `yes`.

Training opt-out does not add `noai`, `noimageai`, `noindex`, or bot-scoped `X-Robots-Tag` directives. Those directives can make a page unavailable for uses that remain enabled. When `SITE_NOINDEX=1`, the site continues to block all crawling in `robots.txt` and sends only `X-Robots-Tag: noindex, nofollow`.

Changing a setting needs a renderer restart. Pages already in the front-door cache keep the old `Content-Signal` header until they expire or are purged, so purge the `site` tag after a change.

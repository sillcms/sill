# ADR-0002: Static build mode beside the live front door

**Status:** Accepted
**Date:** 2026-12-07
**Deciders:** owner

## Context

ADR-0001 made the Go binary the public front door: Astro renders privately on a cache miss and a publish purges only the pages it changed, so there are no rebuilds. Some sites are better served as plain files: the cheapest hosting, nothing to patch on the public side, and no API reachable from the internet. The owner wants the CMS itself to offer that, not a hand-run `astro build`.

## Decision

A site runs in one of two rendering modes, `live` (the default) or `static`, chosen with `SITE_RENDER_MODE` until site settings exist (#89).

- **live:** ADR-0001 unchanged.
- **static:** the `static` publisher runs `astro build` with `OUTPUT=static` after the publish debounce, as the existing queued publish job. One build runs at a time; publishes during a build are coalesced into the next one. Each build goes into a new folder under `STATIC_OUTPUT_DIR` and a `current` link switches only after a successful build, so a failed build leaves the last good site live. The Go front door serves `current` as plain files, keeping redirects, media and the not-found log. The same output can be shipped elsewhere through the existing signed webhook, and later by direct upload (#91).

In static mode the API is needed at build time (Astro reads published content), by editors, and by interactive requests only: forms and other server actions go to one small public endpoint group (#92), so the rest of the API can stay private.

## Options considered

| | Live (ADR-0001) | Static build | Hand-run export |
| --- | --- | --- | --- |
| Publish cost | purge affected tags | full rebuild, debounced | manual |
| Public attack surface | front door + private renderer | plain files | plain files |
| Needs a running API for visitors | yes | only for forms and actions | only for forms and actions |
| Redirect statuses | 301, 302, 307, 410, 451 | all when the Go front door serves the files; 301/302/307 on most static hosts | same as static |
| Draft previews | yes | through the live renderer only | no |

## Consequences

- Easier: hosting on any static host or CDN, and a public site with no server-side code path.
- Harder: every publish rebuilds the whole site, so large sites publish more slowly than in live mode. Incremental static builds are not planned.
- Every public feature must state its static-mode behavior (#93). Markdown mirrors, `llms.txt`, sitemaps and `robots.txt` are build outputs in both modes.

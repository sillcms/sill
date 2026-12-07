# Static build mode: publisher and serving (#90, #91 first part)

Lane: Devin. Read `docs/adr/0002-static-build-mode.md` first; it is the contract.

## Build

1. Config (`api/internal/config/config.go`, smallest edit): `SITE_RENDER_MODE` (`live` default | `static`), `STATIC_OUTPUT_DIR` (default `./data/site`), `WEB_DIR` (default `../web`, the Astro project), `STATIC_BUILD_CMD` (default `bun run build`), `STATIC_BUILD_TIMEOUT` (default `10m`). `PUBLISHERS` accepts `static`; `SITE_RENDER_MODE=static` requires it.
2. `api/internal/deploy/static.go` (new): `StaticPublisher` implements `Publisher`. It runs the build command in `WEB_DIR` with `OUTPUT=static`, `CMS_API_URL` and `CMS_PUBLIC_TOKEN` in its environment and Astro's output dir pointed at a new folder `STATIC_OUTPUT_DIR/builds/<UTC timestamp>-<short id>`. On success it atomically replaces the `STATIC_OUTPUT_DIR/current` symlink (create the new link beside it, then rename) and deletes all but the newest 3 builds. On failure or timeout it removes the partial folder, keeps `current`, and returns an error so the existing job retries and logs it in `deploys`. Capture the last 64 KB of build output into the error. Only one build at a time across instances: take a PostgreSQL advisory lock for the duration. Tags are ignored: a static build always rebuilds everything.
3. Serving (`api/internal/sitecache/static.go` new, plus the smallest wiring edit in `frontdoor.go`): in static mode the front door still applies redirects first and still serves `/media/*`, then serves files from `current` (`/x/` → `x/index.html`, exact files such as `/robots.txt`, `.md` mirrors, `sitemap-*.xml`) with correct content types, `ETag`, `Cache-Control: public, max-age=60`, and the built `404.html` with status 404 (recording the not-found hit as today). No renderer is contacted and the page cache is not used. Path traversal must be impossible: resolve inside `current` only, reject `..`, dotfiles and symlinks that leave the folder.
4. `api/cmd/server/main.go`: wire the publisher and the mode. With `SITE_RENDER_MODE=static`, queue one build at startup when `current` does not exist yet.
5. Tests: `deploy/static_test.go` using a fake build command (a small shell script written by the test) for success, failure keeping `current`, timeout, and pruning to 3; `sitecache/static_test.go` for path mapping, 404 page, redirects still first, traversal attempts, and content types.
6. Docs: `docs/guides/hosting.md` gets a "Static mode" section; variables go in `docs/reference/configuration.md` and `.env.example`.

## Out of scope

The admin setting (#89; env only for now), direct upload to Cloudflare Pages, Netlify or S3 (#91 second part), forms (#92).

## Done when

With `SITE_RENDER_MODE=static PUBLISHERS=static`, publishing an entry produces a new build, `current` switches, the front door serves the new page without the Astro server running, a broken build leaves the old site up, and `scripts/check.sh` passes.

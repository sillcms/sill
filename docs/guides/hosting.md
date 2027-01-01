# Hosting

Sill is self-hosted: you run it on infrastructure you control, and there is no hosted Sill service. It needs only containers and PostgreSQL. We recommend Railway, a Hetzner server or any Docker host; these are suggestions, not partners or services we run. Expose only the front door publicly. Use [Deploy to Railway](deploy-railway.md) or [Deploy to a plain Docker host](deploy-docker.md) for a step-by-step setup, and [Server requirements](server-requirements.md) to choose CPU, memory and disk for the services.

## Static mode

Static mode serves the public site as files instead of proxying page requests to a running Astro renderer. The API still runs for editors and for builds; visitors reach only the Go front door, which applies managed redirects, serves `/media/*`, and then serves files from `STATIC_OUTPUT_DIR/current`. When no file answers a page address and the build holds the page under its canonical spelling, the front door answers one 301 there, as the live site does (see [Slugs](../reference/api.md#slugs)). On a disk that ignores letter case, such as a Mac's, the file is served under the other spelling instead.

To enable it, make the `web/` checkout, its installed dependencies and the build tool available to the API process, then configure the API:

```sh
SITE_RENDER_MODE=static
PUBLISHERS=static
STATIC_OUTPUT_DIR=/var/lib/cms/site
WEB_DIR=/srv/cms/web
CMS_API_URL=http://127.0.0.1:8795
```

The default `STATIC_BUILD_CMD` is `bun run build`. Change it when the host needs a different build entrypoint. The publisher runs the command in `WEB_DIR` with `OUTPUT=static`, the public API settings, and a per-build `ASTRO_OUT_DIR`. `ASTRO_BUILD_REPORT` is the path of a small JSON file, `{"page":"/blog/hello/"}`, that the build keeps naming the page it is rendering; deploy history reads the failed page from it. A custom build that does not write it only leaves that field empty. The build also reads `SITE_URL`, `SITE_NOINDEX`, `SITE_THEME` and the `SITE_AI_*` settings from the API's environment, so set them on the API as you would on the renderer; database URLs and deploy hook settings are not passed to it.

With several API replicas, `STATIC_OUTPUT_DIR` must be storage that every replica mounts: one replica runs each build, and the others serve it from the shared folder. One build runs at a time across replicas. On separate local disks, run static mode as a single instance. When no `current` build exists, the server queues one as soon as its API listener is ready.

`SITE_RENDER_MODE` is the starting mode. Once `PUBLISHERS` includes `static`, an administrator can switch between `live` and `static` with the `render_mode` site setting (`PUT /api/v1/admin/settings`), and that saved choice wins over the environment; saving `null` goes back to the environment. Publishes run the static build only while the site is in static mode. Switching to static queues a build and keeps the site rendering live until that build is ready. The publish that the switch to live queues removes the `current` link, so a later switch back does not serve the old build. A switch back before that publish has run keeps the old build until the next one is ready, the same wait as for any change in static mode. On a host without a renderer, a switch to live by mistake leaves visitors with errors until a new build is ready; to bring the last build back at once, wait until no publish is running, note the newest folder in `builds/`, switch back to static and run `ln -sn builds/<folder> current` in `STATIC_OUTPUT_DIR`. The old build still holds its pages that were unpublished while the site was live, so visitors see those again until the new build is in service, and longer if that build fails. The command fails when the new build that the switch starts is already in service, and then nothing is left to do. A host that serves `STATIC_OUTPUT_DIR/current` with its own web server has nothing to serve there while the site is live. Switching to live only works on a host that also runs the Astro renderer at `RENDER_ORIGIN_URL`.

Each successful build is written to a new directory under `STATIC_OUTPUT_DIR/builds/`, then `current` switches to it atomically. The newest three builds are kept. A failed or timed-out build removes its partial output, leaves the previous `current` untouched, and is recorded as failed in the deploys list.

Without `MEDIA_PUBLIC_URL`, every build holds its own copy of the uploads its pages use. Leave room for about four copies of the used media: the three builds kept and the one being made.

A deleted upload stays in the older builds until newer ones replace them, and after a switch to live the builds stay on disk until you remove them. A static host may keep earlier deployments reachable at their own addresses, as Cloudflare Pages does, so remove those there when a deleted file must disappear.

With `pages` in `PUBLISHERS`, each successful build is also uploaded to the connected publishing host; see [Publish a static site to Cloudflare Pages](publish-to-cloudflare-pages.md) or [Publish a static site to Netlify](publish-to-netlify.md).

Draft previews need the live renderer. In static mode the front door answers `/preview/<token>` as the static build would, with the 404 page, and a static export has no preview route. The editor then opens in the form view without **Visual**, **Live preview** and **Share preview…**, and **Preview** says why it can't show the draft. To preview drafts, switch the site to `live` on a host that runs the renderer.

### Comment forms in static mode

A static export cannot accept a form POST by itself. To keep visitor comments available in static mode, serve the existing comment-form endpoints from Sill at one exact interactive origin:

```sh
PUBLIC_INTERACTIVE_ORIGIN=https://forms.example.com
RENDER_ORIGIN_URL=http://127.0.0.1:4321
```

Set `PUBLIC_INTERACTIVE_ORIGIN` on the API and on the renderer. The static publisher passes the API's value to each build, so changing it takes effect after the API and renderer restart and the site is republished. The repository's compose file passes it to both services. The renderer is still required in static mode for the form, error and thank-you pages; the API refuses to start when the interactive origin is set but `RENDER_ORIGIN_URL` is only its implicit default. Keep the renderer private: visitors should never reach it directly.

The value is an exact origin, not a host pattern: no path, query, fragment, credentials or wildcard. Use `https` in a public deployment. In live mode the setting does not change where the form is served or which origin may post it: the form stays on `SITE_URL`. When the renderer also has it there, the form pages link back to the entry at `SITE_URL`.

Expose only what the linked form needs at that origin. For nginx in front of the front door on the same machine:

```nginx
server {
    listen 443 ssl;
    server_name forms.example.com;

    # TLS certificate settings go here.

    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    location /_comments/ { proxy_pass http://127.0.0.1:8080; }
    location /_astro/    { proxy_pass http://127.0.0.1:8080; }
    location /theme/     { proxy_pass http://127.0.0.1:8080; }
    location = /scheme.js { proxy_pass http://127.0.0.1:8080; }

    location / { return 302 https://example.com$request_uri; }
}
```

`/_comments/` is the form. `/_astro/`, `/theme/` and `/scheme.js` are only the style and enhancement files its pages use; when a file already exists in the static build the front door serves that copy, and only a missing file under those two asset prefixes is asked of the renderer. Every other renderer route stays closed because the proxy never forwards it. In this example every other path goes to the same path of the site at `SITE_URL` (`https://example.com` here), so the menu links on the form page work. The form and thank-you pages link back to the entry at `SITE_URL`.

When the proxy forwards visitor addresses with `X-Forwarded-For`, list its address in `TRUSTED_PROXIES` (for a local nginx, `127.0.0.1/32`) or all visitors share one rate-limit budget. If the interactive origin is a dedicated host, it needs its own TLS certificate and DNS record; no DNS or hosting account change is made by Sill. When Sill or the renderer is offline, the static pages stay online but these form links fail.

The same `form-action 'self'` rule in a strict Content-Security-Policy covers the form on its own origin. Do not add CORS headers for it: the ordinary navigating form POST does not use CORS.

### Search in static mode

A static build writes a search index to `pagefind/` next to the pages. The search page of each language, such as `/search/` and `/he/search/`, downloads the parts of the index that a search needs and searches them in the visitor's browser with [Pagefind](https://pagefind.app) 1.5.0 (MIT license). No search reaches the API, so search works on a host that has only the exported files, and while the API is down. The program that writes the index is installed with the other packages in `web/`; the build does not download it.

- **What it finds.** The title and the text of every published entry in an active language, when its type has `Search` on and its page is not `noindex`. Menus, headers, footers and list pages are not searched. The text is what the page shows, so a visible custom field is found even when it is not marked `Searchable()`, which live mode requires.
- **When it changes.** The index belongs to the build, so a published change is found once the next build succeeds. When the index cannot be written, the build fails and the previous site stays online.
- **Languages.** A search page finds entries in its own language only. English and Arabic words are found in many other forms of the same word, for example "مكتبة" in a text that has "المكتبة". Pagefind has no such rules for Hebrew. It finds a Hebrew word as it is written, and longer words that start with it: "הילד" finds "הילדים", and "ילדים" does not.
- **Without JavaScript.** The search page says that search needs JavaScript and shows no form. The rest of the site works without it.
- **Size.** Measured on a laptop with 1,000 posts of about 400 words each: the index added 3.1 MB to the export (16.3 to 19.6 MB in all) and about 1.2 seconds to a 2.2-second build. A visitor's first search downloaded 139 KB, and later ones 25 to 57 KB.

The front door sends no `Content-Security-Policy` for the site. If your host or proxy sends one, search and the comment form need these directives:

- `script-src 'self' 'wasm-unsafe-eval'`: Pagefind is a script on your own site that runs WebAssembly. `'wasm-unsafe-eval'` allows WebAssembly and not `eval()`, so `'unsafe-eval'` is not needed, and neither is `'unsafe-inline'`.
- `connect-src 'self'`: the script downloads the index from your own site.
- `form-action 'self'`: the visitor comment form posts to its own site.

The repository's tests run the home page and the search of each bundled theme under this strict policy. It assumes that media is on the site's own origin. Add the origins that your site loads anything else from, such as analytics:

```text
Content-Security-Policy: default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'
```

When the policy blocks the index, the search page reports that it could not download it and offers to try again.

A theme with a `Search` template of its own shows static search with the `StaticSearch` component; see `web/src/components/StaticSearch.astro` and the bundled themes' `search.astro`.

### Static mode on other hosts

A static export can also be served by another host: a CI build with `OUTPUT=static` triggered by a deploy hook from `DEPLOY_HOOKS` or the legacy `DEPLOY_HOOK_URL`, uploaded to Netlify, Cloudflare Pages or a plain file host. Sill can also [publish directly to Netlify](publish-to-netlify.md). The front door then no longer sees visitors' page requests, so some features depend on the host:

| Feature | Go front door (static mode) | Netlify | Cloudflare Pages | Plain file host (nginx, S3, GitHub Pages) |
| --- | --- | --- | --- | --- |
| Redirects 301, 302, 307 | yes, read from the database, no rebuild | 301 and 302; Sill's Netlify upload translates unsupported 307 to 302 | yes, from `_redirects` at build time | no, unless you translate `_redirects` into the host's own rules |
| Redirects over existing pages | yes | Sill's Netlify upload forces active rules before import fallbacks; a raw export needs this translation | yes | depends on the host's rules |
| Redirects 410, 451 | yes | no: `_redirects` lists them as comments | no: `_redirects` lists them as comments | no |
| Redirect hit counts | yes | no | no | no |
| Other spellings of an address, such as capital letters ([Slugs](../reference/api.md#slugs)) | one 301 to the canonical spelling | 404 | 404 | 404 |
| Media (`/media/...`) | served by the front door; the build also carries copies of the uploads its pages use | uploads the build uses are copied into it at `/media/...`, and resized images are files in the export; with `MEDIA_PUBLIC_URL` media addresses point there instead | same as Netlify | same as Netlify |
| Not-found log | yes, recorded by the front door | through the beacon below | through the beacon below | through the beacon below |
| Draft previews | no | no | no | no |
| [Search](#search-in-static-mode) | yes, in the browser | yes, in the browser | yes, in the browser | yes, in the browser |
| Site icon at `/favicon.ico` | yes, as `image/png` | yes; `_headers` sets `image/png` | yes; `_headers` sets `image/png` | only when the host is configured for `image/png`; it does not read `_headers` |

The site icon is loaded as an image like the rest of the media library. When media lives on another origin, allow that origin in `img-src`; there is no separate icon directive.

The media copies are written by Sill's static publisher after the Astro build. A hand-run `OUTPUT=static` CI build has no access to object storage; with no `MEDIA_PUBLIC_URL`, that export links uploads at the address the build reads them from, so `CMS_MEDIA_URL` must be an address visitors can reach. A CI job that copies the referenced uploads into the export at `/media/...` sets `STATIC_MEDIA_COPIED=1` for the build, and the pages then link the copies. Sill's publisher sets it itself.

Image placeholders (the blurred preview shown while a photo loads) are inline `data:` images. A `Content-Security-Policy` on the host must allow `data:` in `img-src`, or browsers block them and the image space stays empty until the photo arrives.

When Plausible analytics is connected, every page except a preview loads `https://plausible.io/js/script.js` as an external file; there is no inline script. A `Content-Security-Policy` must allow `https://plausible.io` in both `script-src` and `connect-src` (the script sends page views there), and needs no `unsafe-inline`.

To keep the not-found log filling, build the export with `NOT_FOUND_BEACON_URL=https://<front door>/api/public/v1/not-found`. The exported 404 page then sends the missing path and the visitor's referrer there with `navigator.sendBeacon`. Limits:

- It counts only visitors whose browser runs JavaScript, so most crawlers are missing from the log.
- The front door records a path only when it would answer a GET of it with 404 too, so the export and the CMS should be built from the same content. A page that exists in the CMS but is missing from an old export is not logged.
- The front door must be reachable from visitors' browsers, and the public API must be on (`PUBLIC_API_RATE` above 0). Each client may send 10 beacons a minute, and the log's usual write budget and filters apply.
- A `Content-Security-Policy` on the static host must allow the front door's origin in `connect-src`.
- Leave it unset for the CMS's own static builds: the static publisher does not pass it, because the front door already records the 404s it serves.

## Download the site as files

A user who may run deploys can make the finished static site without putting the site into static mode: open **Publishing**, use **Create files** in **Host it yourself**, and download `site.zip` when it is ready. Creating runs the same static build in a separate output folder and never moves `STATIC_OUTPUT_DIR/current`, so it does not change what visitors are served. One creation runs at a time and shares the static build lock with deploys.

The API host needs the same build prerequisites as static mode even while the site renders live: the `web/` checkout with its installed dependencies and build tool at `WEB_DIR`, and an existing directory at `STATIC_OUTPUT_DIR` for the ZIP and its temporary build. When either directory is missing the card says which one instead of offering a creation that would fail. Leave room for a temporary build and the new ZIP next to the previous one, each about the size of the used media plus the pages. A ZIP made before an upload was deleted still holds it until you create the files again.

The files are made for the site address the build used. Links, canonical addresses and the site map use `SITE_URL`, so change that address and create the files again before uploading them somewhere else. Publishing another change does not change a ZIP that was already made; create and upload it again when visitors should see the change.

Unpack `site.zip` and upload everything inside it, including hidden files and directories, to the folder the web server shows to visitors. Do not upload the ZIP file itself as a page. With a newer ZIP, replace the whole folder, or sync it so that files missing from the ZIP are deleted. Files copied over an older upload leave unpublished pages and deleted media online at their old addresses. The export includes the pages, styles, scripts, search index, media used by the build, `404.html`, `_redirects` and `_headers`.

### Redirects, headers and the 404 page on the web server

After the files are uploaded, Sill's front door is no longer part of a visitor's request. `_redirects` and `_headers` are data files for hosts that support that format; a plain web server does not apply them by itself.

| Host | `_redirects` and `_headers` | Custom 404 |
| --- | --- | --- |
| Netlify | Applied by the host; see the [redirects](https://docs.netlify.com/routing/redirects/) and [headers](https://docs.netlify.com/routing/headers/) documentation | `404.html` at the root is used |
| Cloudflare Pages | Applied by the host; see the [redirects](https://developers.cloudflare.com/pages/configuration/redirects/) and [headers](https://developers.cloudflare.com/pages/configuration/headers/) documentation | `404.html` at the root is used |
| Apache | Translate the rules into `.htaccess` or the virtual host, for example `RedirectMatch 301 ^/old-about/?$ /about/`; header rules need `mod_headers` (`Header always set ...`), and `speculationrules.json` needs `ForceType application/speculationrules+json`. See [mod_alias](https://httpd.apache.org/docs/2.4/mod/mod_alias.html#redirect), [mod_headers](https://httpd.apache.org/docs/2.4/mod/mod_headers.html) and [ErrorDocument](https://httpd.apache.org/docs/2.4/mod/core.html#errordocument) | `ErrorDocument 404 /404.html` |
| nginx | Translate the rules into the server configuration, for example `location = /old-about { return 301 /about/; }`; response headers use `add_header ... always` so they also apply to a 404, and `speculationrules.json` needs its content type overridden. See [return](https://nginx.org/en/docs/http/ngx_http_rewrite_module.html#return), [add_header](https://nginx.org/en/docs/http/ngx_http_headers_module.html#add_header) and [error_page](https://nginx.org/en/docs/http/ngx_http_core_module.html#error_page) | `error_page 404 /404.html;` |
| Another file host or object store | Check the host's own redirect and header rules; without them the managed redirects and the export's headers do not apply | Check the host's custom error-page setting |

A separate host sends its own headers, not the front door's. The front door makes PDFs download, and `_headers` asks for the same with `Content-Disposition: attachment` for `/media/*.pdf`. Cloudflare Pages reads that rule. On a host that does not apply it, PDFs open in the browser on your site's own address unless you set that header there; check one after uploading.

An Apache redirect with `Redirect` appends the rest of the request path, so an exact redirect uses `RedirectMatch`. A `Files` block gives `speculationrules.json` the type `_headers` asks for:

```apache
RedirectMatch 301 ^/old-about/?$ /about/

<Files "speculationrules.json">
  ForceType application/speculationrules+json
</Files>
```

An nginx `location` without `=` also matches longer paths, so an exact redirect uses `location =`; the address with a trailing slash is a different exact address. `always` sends the header on error responses too. Copy the header values from the `_headers` file in your own export, because the site's settings decide them:

```nginx
location = /old-about { return 301 /about/; }
location = /old-about/ { return 301 /about/; }

location = /speculationrules.json {
  types { }
  default_type application/speculationrules+json;
}

add_header Content-Signal "search=yes, ai-input=yes, ai-train=no" always;
```

Only 301, 302 and 307 redirects are active lines in `_redirects`; 410 and 451 responses are listed there as comments because the format cannot express them. On Apache, nginx and hosts with another rule syntax, translate pattern redirects by hand rather than copying the file verbatim. Header blocks matter for the AI content signal and for `Speculation-Rules`; a host that does not apply `_headers` can still serve the pages, but without those response headers.

Test an uploaded redirect, a missing page and one page's response headers after uploading. Static hosts differ in whether a directory index, a trailing slash and a custom 404 are automatic.

## Docker

The repository includes a multi-stage `api/Dockerfile` (static binary, non-root) and optional
compose profiles for the whole stack:

```sh
docker compose --profile app up -d --build
```

The `app` profile starts PostgreSQL, the API/front door and the Astro renderer. The web image runs
Astro's production Node server. In a real deployment expose only the front door (`8080`) publicly; keep
the API (`8795`), renderer (`4321`) and PostgreSQL (`5442`) private. Compose binds those three to
`127.0.0.1`, so they are reachable from the host but not from other machines; the containers reach each
other on the compose network. Compose refuses to start until `POSTGRES_PASSWORD` is set (in `.env` next to
`docker-compose.yml`); choose a long random URL-safe value, because it is also placed in the API's
`DATABASE_URL`. The password only applies when the PostgreSQL volume is first created.

### Pinned images

Base images in both Dockerfiles, `docker-compose.yml` and `.github/workflows/check.yml` are pinned by
digest, with the tag kept for readability (`postgres:17@sha256:...`); Docker pulls by the digest and
ignores the tag. To bump one, pick the new tag, read its multi-platform index digest and replace the
whole reference everywhere it appears:

```sh
docker buildx imagetools inspect postgres:17 --format '{{json .Manifest.Digest}}'
grep -rn 'postgres:17@' api/Dockerfile web/Dockerfile docker-compose.yml .github/workflows
```

`scripts/agent-readiness.sh` pins `agent-readiness-cli` to an exact npm version; bump it there.

### Railway notes

Railway can run the API image directly from `api/Dockerfile`, plus a separate web service and a
PostgreSQL database. Set `DATABASE_URL` from Railway PostgreSQL and point `RENDER_ORIGIN_URL` at the web
service's private Railway address and port. Route the public Railway domain only to the front-door
port (`8080` or the port configured in `SITE_LISTEN_ADDR`). No Railway build hook or CDN feature is
required for normal cache invalidation.

### A CDN in front

A CDN placed in front of the front door can be purged on publish with the `cdn` publisher, by cache
tag or, for a CDN that purges only by URL, with `CDN_PURGE_MODE=urls`. See
[Purging a CDN](caching-and-publishing.md#purging-a-cdn) for the settings.

### Hetzner notes

On a Hetzner VM or container host, use the compose `app` profile or the two images directly. Put a
TLS terminator (for example Caddy or nginx) in front of `8080`, keep `8795`, `4321` and `5442` on the
private interface/firewall, persist the PostgreSQL volume, and back up PostgreSQL. Because purges use
PostgreSQL LISTEN/NOTIFY, multiple API replicas can run behind the same load balancer without Redis.
Rate limits and the key that exempts the site's own searches are kept per replica, so with replicas
read [Rate limits](../reference/api.md#rate-limits) first.

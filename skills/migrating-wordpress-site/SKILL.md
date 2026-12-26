---
name: migrating-wordpress-site
description: >-
  Move a whole WordPress site to Sill: export WXR and users, scan and import content, port the
  theme, place plugin behavior, and verify content, feeds and old URLs. Use when a task asks to
  migrate, move or import a WordPress site, or to scan a WXR export. Do NOT use for a users-only
  import (sill-cli), for porting
  only a WordPress theme (wordpress-theme-port) or mapping one WordPress plugin
  (wordpress-plugin-port).
---

# Migrate a WordPress site to Sill

Take the migration in this order: export the source data, scan it, read the scan report, import the content, port the theme, map plugin behavior, then verify the site and its old addresses. Do not reorder the scan and import: the scan is the dry run that shows what the import can represent before it writes.

This skill covers both sources: the WXR export file, and scanning the WordPress MySQL database directly with the `sill wordpress scan` CLI command. Both feed the same scan, import, checkpoint and redirect pipeline, so every step after the scan is identical. Choose the database route when the WordPress database is reachable from the machine the CLI runs on; choose the WXR route when it is not, or when the export file already exists. Comments and custom post types are counted by either scan but not imported yet.

## Secret boundaries

- Never read `wp-config.php`, a database connection string, a `.env` file, an API token or a user password into the repository or the chat. Use the deployment's secret mechanism and shell environment variables.
- The WordPress users export contains password hashes. Treat the users export as a secret: keep it outside the repository, do not print or paste its contents, and pass only its file path to `sill users import`.
- Keep the Sill administrator token in an environment variable such as `SILL_TOKEN`. Do not write it to a file in the repository.

## Importer status

This checkout includes the following WXR importer slices. An older deployment may not include all of them; check its OpenAPI document and scan report before starting an import.

| Slice | Implemented by |
| --- | --- |
| WXR scan, run checkpoints and WordPress-ID map | Shipped with [#468](https://github.com/sillcms/sill/issues/468) |
| Posts, pages, authors, categories and tags | Shipped with [#469](https://github.com/sillcms/sill/issues/469) |
| Media fetching and attachment relationships | Shipped with [#470](https://github.com/sillcms/sill/issues/470) |
| Navigation menus | Shipped with [#471](https://github.com/sillcms/sill/issues/471) |
| Permalink preservation and 301 redirects | Shipped with [#472](https://github.com/sillcms/sill/issues/472) |

Set these shell variables for the examples: `CMS_API` is the admin API origin (for local development, `http://localhost:8795`), `SITE_ORIGIN` is the public front-door origin (for local development, `http://localhost:8080`), `WXR_FILE` is the path to the WXR export, `WP_USERS_FILE` is the path to the users export, and `RUN_ID` is the **scan** run's id, which the upload returns. The import in step 4 is a second run with its own id, `IMPORT_RUN_ID`. Use an administrator token with the `imports:manage` capability in `SILL_TOKEN`.

## Destination

Name the destination Sill instance before you write anything, and rehearse the whole migration on a non-production instance first.

- Before step 2, confirm that `CMS_API` points at that instance.
- Before step 4, confirm the database host and name the CLI will use without printing `DATABASE_URL`, and run the CLI from the same commit as the server: any connecting command applies pending migrations first.
- When the destination already holds content, take a backup with [Backups](../../docs/guides/backups.md) before step 4.
- Stop for the owner's go-ahead before any write to a production instance.

## 1. Read the WordPress data

### The database route

When the WordPress MySQL or MariaDB database is reachable from the machine that runs the `sill` CLI (the same machine and checkout as the Sill server, because the scan artifact is written to the server's `EXPORT_DIR` and the scan job runs on the server), scan the database directly:

```sh
export WORDPRESS_DATABASE_URL='user:password@tcp(host:3306)/wordpress'
(cd api && go run ./cmd/sill wordpress scan --table-prefix wp_)
```

- `WORDPRESS_DATABASE_URL` is a MySQL DSN in the go-sql-driver form. Pass it through the deployment's secret mechanism as an environment variable: never as a command argument, where the process list would show it, and never in a file inside the repository. The address and password never reach a log line, the scan run row or the stored snapshot.
- When the database is on another machine, add `?tls=true` to the address or go through an SSH tunnel: without either, the content and user data cross the network unencrypted.
- Use a database user with only the `SELECT` privilege. The reader opens one read-only transaction with a consistent snapshot and never writes.
- `--table-prefix` defaults to `wp_`; letters, numbers and underscores only.
- The command prints the scan run's id as `RUN_ID` and waits for the server to finish the scan. The scan counts posts, pages, terms, authors, media, menus and the comments and custom post types it does not import, exactly like the WXR scan, and writes no content. Everything after the scan — reading the report, starting the import, retries — is the shared pipeline in steps 3 and 4, and `sill wordpress import <scan-run-id>` starts the import without the admin API (add `--create-accounts` for the same author account creation a browser session starts).
- The database's `permalink_structure` option is what post and page addresses are derived from; the scan report's `permalinks.objects` rows are the mapping to check, as in the WXR route.

When the database is not reachable, export the files instead:

### The WXR route

On the WordPress server, export one complete WXR file. Do not pass WP-CLI's `--skip_comments`, `--skip_authors` or `--skip_terms`: the scan must count comments, authors, terms and navigation even when a later slice cannot import them. WP-CLI splits files at 15 MB by default, while the scan accepts one upload of at most 64 MiB, so ask for one unlimited stream:

```sh
MIGRATION_DIR=$(mktemp -d "${TMPDIR:-/tmp}/wordpress-migration.XXXXXX")
WXR_FILE="$MIGRATION_DIR/wordpress-export.xml"
wp export --stdout --max_file_size=-1 > "$WXR_FILE"
```

If the resulting file is over 64 MiB, or the scan answers `422` that the file is too large or complex to scan (above 50,000 items or 2,000,000 XML elements), stop and report that the shipped scan cannot accept it. Do not trim content out of the export to make it fit.

Export the users separately for the password-aware users importer:

```sh
WP_USERS_FILE="$MIGRATION_DIR/wp-users.json"
wp user list --fields=user_login,user_email,display_name,user_pass,roles --format=json > "$WP_USERS_FILE"
```

Both files are made on the WordPress server, but the scan upload and the CLI read them where you run them. Copy them to that machine over a private channel such as `scp`, and after the import delete the users export from both machines: it holds password hashes.

WXR does not contain attachment files themselves, only attachment records and URLs. It also does not contain WordPress settings, widgets, plugin configuration or password hashes.

## 2. Run the scan (WXR route only)

With the database route the CLI has already queued and waited for the scan; continue at step 3. With the WXR route, upload the WXR file as multipart field `file` to `POST /api/v1/admin/imports/wordpress/wxr`:

```sh
curl -sS -X POST \
  -H "Authorization: Bearer $SILL_TOKEN" \
  -F "file=@$WXR_FILE" \
  "$CMS_API/api/v1/admin/imports/wordpress/wxr"
```

A valid upload returns `202` with `{"data":{"id":...,"status":"queued",...}}`; save `data.id` as `RUN_ID`. A malformed or too complex file returns `422`, a file over 64 MiB returns `413`, and a request without the `file` field returns `400`, with no import run queued. The scan writes no entries, users, terms, media, menus or redirects.

Poll `GET /api/v1/admin/imports/wordpress/runs/:id` until `data.status` is `scanned` or `failed`:

```sh
curl -sS \
  -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/imports/wordpress/runs/$RUN_ID"
```

When a scan fails before completion, resume the same run with `POST /api/v1/admin/imports/wordpress/runs/:id/retry`; do not upload the file again as a replacement for a retry:

```sh
curl -sS -X POST \
  -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/imports/wordpress/runs/$RUN_ID/retry"
```

## 3. Read the scan report

Read the same run endpoint and inspect `data.report` before importing:

```sh
curl -sS \
  -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/imports/wordpress/runs/$RUN_ID"
```

The report fields are:

- `posts`, `pages`, `categories`, `tags`, `authors`, `media`, `menus` and `comments`: source counts used later for verification.
- `unsupported_post_types`: custom post type names and counts. They have no destination in the proof-of-concept importer.
- `unsupported_content` and `unsupported`: objects whose markup uses Elementor, Divi or WPBakery. `unsupported` lists at most the first 100 objects; `unsupported_content` counts all of them.
- `page_builders`: the builder names detected anywhere in the export.
- `permalinks.kept` and `permalinks.need_redirect`: how many published posts and pages already use the exact Sill path versus how many have a `redirect` or `unavailable` outcome. It treats posts as `/blog/<slug>/`, pages as `/<slug>/` and a page whose slug is `home` as `/` in the default language, including the trailing slash.
- `permalinks.objects`: the per-object mapping the import uses. Each row has `kind` (`post`, `page`, `category`, `tag`, `author` or `attachment`), `source_id`, `source_path`, `destination_path` and `outcome` (`kept`, `redirect` or `unavailable`); a post can also carry the inferred WordPress `structure`, and an unavailable row carries `reason`. Read these rows rather than reimplementing the mapping from `<link>` values.

Use the report to decide whether the site is inside the proof-of-concept importer's scope. A site that depends on unsupported page-builder layouts, custom post types or comments is not fully migrated by the importer even when its posts and pages import.

## 4. Run the import

Before writing, confirm that the deployed `GET /api/v1/openapi.json` lists the import route below and that the completed scan report includes `permalinks.objects`. Check its API behavior against [docs/reference/api.md](../../docs/reference/api.md). If the deployment lacks a required importer slice, stop: do not improvise it through `sill entries import` or individual entry, media, menu and redirect API writes, because those paths do not use the importer's persisted WordPress-ID map, checkpoints, retry behavior or permalink mapping.

Record the adjusted entry, term, media and menu counts that [Verify the migration](#7-verify-the-migration) uses as the destination baseline. Then import the WordPress users. The CLI reads `DATABASE_URL` from its environment; provide it through the deployment's secret mechanism, not in chat:

```sh
(cd api && go run ./cmd/sill users import "$WP_USERS_FILE")
```

`WP_USERS_FILE` is the path to the users export. Run this before content execution because WXR carries authors without password hashes and the users importer skips an email that already exists. The command prints `imported <n> users` on stdout. Read stderr for users skipped because their role has no Sill equivalent, users already in Sill, and users who need a password reset because their hash cannot be stored.

Then start the content import from the finished scan. It imports authors, categories, tags, media attachments, posts, pages and navigation menus, writes safe permalink redirects, and answers `202` with a new import run:

```sh
curl -sS -X POST \
  -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/imports/wordpress/runs/$RUN_ID/import"
```

Save that run's `data.id` as `IMPORT_RUN_ID`; starting the import again for the same scan returns the same run. Poll `GET /api/v1/admin/imports/wordpress/runs/$IMPORT_RUN_ID` until `data.status` is `succeeded` or `failed`. After a failure, `POST /api/v1/admin/imports/wordpress/runs/$IMPORT_RUN_ID/retry` resumes from the checkpoint without duplicating imported objects or downloading completed attachments again.

`failed` can be temporary: the worker makes up to three attempts by itself, and the status is `failed` between them. Keep polling for a few minutes before you act; calling `/retry` while an attempt is still due does no harm, because it never starts a second job for the run. While the run is `failed`, `data.error` names the stage that stopped, such as `could not import the export file`. The cause is in the server log, not in the response.

A finished run's `data.import_report` holds counts and lists:

- `entries_created`, `users_created`, `terms_created`, `media_created` and `menus_created` count what this run wrote; the matching `*_skipped` fields count what was already there, and `users_existing` counts authors linked to an account Sill had.
- `entry_errors` lists each post or page whose converted content fails Sill's content checks, such as a body over 2,000 blocks, by `source_id`, `type`, `title` and `reason`. It is not imported and the run carries on; create it by hand. The field is absent when there are none.
- `objects_skipped` counts the export's items the importer does not read: custom post types, revisions, trash and auto-drafts, attachments without a file URL, and menu items that are not published. Nothing lists them one by one.

A password-protected post or page imports as a draft, because Sill has no password-protected public entries, and so does a scheduled one whose date has passed. Both count in `entries_created` but are not public.

Attachments are fetched only from public HTTP and HTTPS addresses, and every redirect target is checked by the same rule. Each imported file becomes Sill media: the featured image of a post or page becomes its cover, and an image in an entry body gets a local `/media/` URL when it is an image whose dimensions are known. Links to other files, such as PDFs, keep their WordPress address.

An attachment that cannot be fetched (unavailable, oversized, unsupported or not on a public address), or whose alt text or caption is too long or not valid text, does not stop the import. When the run succeeds, `data.import_report.media_errors` lists each one by `source_id` and `reason`; a `failed` run shows them only after a retry completes. An image in an entry body stays as an HTML block that still points at the WordPress host, and so breaks once the old site is gone, in three cases: its import failed, the export has no attachment for it, or neither the file nor the entry gives its dimensions. `media_errors` lists only the first case, so search the imported entries for the old host name too.

The importer cannot attach a failed file to entries it has already imported: `/retry` answers `409` once a run has succeeded, and a later import of the same export fetches the failed attachments again but skips the entries that already exist. For each listed attachment, upload the file in the media library, replace the image in each entry body that uses it, and set the cover of each entry that had it as its featured image: such an entry was imported with no cover. Compare `media_errors` with the scan report before treating media migration as complete.

Each WordPress `nav_menu` term becomes a Sill menu in the site's default language, even when it has no items. Its Sill location is the WordPress menu slug normalized to a Sill slug (lowercase, other characters turned into hyphens, at most 100 bytes), not the theme location such as `primary` or `footer`: when you port the theme, map its menu locations to these slugs. Item order and parent-child structure carry over. Only published menu items with a WordPress ID are read; draft, pending, trash and auto-draft items are dropped without a report. Items for imported posts and pages link those entries, and custom links with a valid site path or HTTP(S) URL keep their label and URL.

These items are skipped and listed in `data.import_report.menu_item_errors` by `source_id`, `menu` and `reason`, without stopping the run: taxonomy, custom-post-type and archive items; items whose post or page was not imported; custom links whose URL is empty, invalid or longer than 2,000 bytes; items too deep or too numerous for Sill's menu limits; and every item under a skipped parent, so one skipped item can remove a whole branch. When a menu already exists at the same location in that language, whether an editor made it or an earlier WordPress menu took the same slug, the import leaves it unchanged, skips the WordPress menu and its items, and lists it in `data.import_report.menu_errors` by `source_id`, `menu`, `location` and `reason`. The import records that decision, so a retry or any later import from the same WordPress site, a fresh export included, skips the menu again, even after the Sill menu at that location is renamed or deleted: build it by hand in the admin, using the WordPress menu as the reference.

WXR authors never carry passwords or roles. An author whose email already exists, such as one the users import above created, keeps that account. Any other author with a usable email address becomes a `contributor` with no password. An author without one gets no account, and their posts import with no author. When a scoped personal token or an OAuth token starts the import, no accounts are created, and only authors an earlier import of the site already linked are used. `data.import_report.account_follow_up` lists every author who needs work, each with its own `reason`, so read it: send a reset link where the reason asks for a password reset; where it says there is no usable email address or that account creation was skipped, create the account by hand and set it as the author of their posts. Change a role only after checking it against the WordPress site.

The same import run writes permalink redirects after the content units. A mapping whose scan outcome is `kept` writes no redirect. A mapping whose outcome is `redirect` writes one exact `301` from `source_path` to `destination_path` when the destination is public and the write is safe; a retry recognizes the same rule and does not duplicate it. The import never overwrites or claims a redirect an editor owns, including one the editor changed after the import wrote it. Import-written redirects carry `only_when_missing: true`: the front door serves one only where the site would otherwise answer `404`, so anything Sill serves at the old address (an entry, a markdown mirror, a theme file, a language fallback page, the redirect that adds a trailing slash) is served instead and the redirect waits. An editor who changes such a redirect makes it an ordinary rule that wins over the site. To report likely collisions early, the import also refuses sources at a live entry, term archive, media file, home path, search page, feed, sitemap, `robots.txt` address, or another file the site serves at its root, such as `llms.txt` or `AGENTS.md`, blog index or term archive (with or without its trailing slash), live paginated archive or its `page/1/` alias, or a broader redirect pattern, and it refuses loops and unsafe paths; these checks are not exhaustive, and the flag is what keeps a live address safe. `data.import_report.permalink_conflicts` lists refused and `unavailable` mappings, missing or non-public imported destinations, and import-written redirects an editor changed or deleted, with `kind`, `source_id`, both paths and an administrator-facing `reason`. `redirects_created` counts writes; `redirects_skipped` counts matching rules already present. Resolve each conflict against the destination site before creating a redirect by hand; do not replace a live address or an editor's rule.

Category archives use the standard `/category/<slug>/` source shape and tags `/tag/<slug>/`, with category parents represented in the source path. Their Sill destinations are `/category/<slug>/` and `/tag/<slug>/` without category parents. WXR does not carry custom permalink-base settings, so a nonstandard category or tag base cannot be inferred: compare those old addresses with the real WordPress site and create any missing safe redirects by hand. Author archive addresses are mapped as `/author/<slugified-login>/` to `/blog/` because WXR does not carry WordPress's author nicename and Sill has no public author archive. Attachment page addresses go to a published parent post or page identified in the export, otherwise to `/blog/`; the import reports a conflict if the destination is not public. No redirect is written for file URLs under `wp-content/uploads/`. Body-image rewriting and other file links follow the attachment behavior described above. Plain `?p=` URLs, off-site links, missing links and unsafe source paths are `unavailable` rather than guessed.

Compare every per-item error and permalink conflict with the scan report before treating the import as complete.

## 5. Port the theme

Load `wordpress-theme-port` and port the theme's templates, design and behavior to `web/src/themes/`. Choose the new theme in Settings → Theme, or set `SITE_THEME` for a site that has none chosen, and exercise the port through the public front door, not only through Astro's dev server. At minimum request the home page and representative imported post and page paths through the front door:

```sh
curl -sS -o /dev/null -w '%{http_code}\n' "$SITE_ORIGIN/"
```

Preserve required license and attribution text for reused theme code and assets.

## 6. Map plugin behavior

Inventory the active plugins and the behavior the site relies on. On a server with WP-CLI, the installed plugin list is available as:

```sh
wp plugin list --status=active --format=json
```

Load `wordpress-plugin-port` for each behavior that matters to the migrated site. Map behavior only to shipped Sill boundaries; do not invent a plugin runtime or a private endpoint to make a migration look complete. Record behavior with no Sill equivalent as not carried over.

## 7. Verify the migration

Use the scan report and the adjusted destination counts from before the import as the baseline. Compare each after-import adjusted total with baseline plus the scan count; equivalently, subtract the baseline from the after-import adjusted total and compare the difference with the scan count. Account for objects the importer explicitly reported as skipped or failed. An unexplained difference is a failed migration.

Read these admin API totals with the same administrator token:

```sh
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/entries?type=post&limit=1"
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/entries?type=page&limit=1"
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/terms?taxonomy=category&limit=1"
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/terms?taxonomy=tag&limit=1"
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/media?limit=1"
curl -sS -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/menus"
```

Compare:

- for posts and pages, each `total` minus that response's `status_counts.trash` with the scan report's `posts` and `pages`, less the entries in `entry_errors` (password-protected posts count too, as drafts; the scan leaves out WordPress trash and auto-drafts, while the unfiltered admin list includes Sill trash);
- the category and tag `total` fields with `categories` and `tags` separately;
- the media `total` field with `media`;
- the increase in objects in the menus response's `data` array with `data.import_report.menus_created`, and `menus_created` plus `menus_skipped` with `menus`. The scan and the import count menus differently: the scan also counts a menu referenced only by unpublished items (draft, pending, private or scheduled), or by items with no WordPress ID, which the import does not read; the import also creates a menu for a `nav_menu` term with no slug, or for items that name a menu without a slug, which the scan does not count. On a repeat import `menus_skipped` also counts the menus an earlier run created, which `menu_errors` does not list. Any other difference needs an explanation, and every entry in `menu_errors` is a menu the site does not have yet.

Then request a sample of old addresses through the Sill front door. Choose `kept` and `redirect` rows from `permalinks.objects` that are not listed in `permalink_conflicts`, covering both outcomes when present and including a category, tag, author or attachment address the mapper reports. Resolve conflict rows separately; excluding them from this sample does not make the migration complete. Replace the old host with `SITE_ORIGIN` and keep the source path exactly, including the path's trailing slash:

```sh
OLD_PATH='/2024/05/example-post/'
curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' \
  "$SITE_ORIGIN$OLD_PATH"
```

For a kept permalink, require `200` and an empty redirect target. For a moved permalink, require `301` as the first status and a `redirect_url` equal to `SITE_ORIGIN` plus that row's `destination_path`. Author archives and attachments without a published parent can correctly target `/blog/`. Request the destination too and require `200` with the expected content; do not accept a redirect chain, a different target, or a `200` page with the wrong content as success. A `200` at a moved permalink's old address means Sill serves something there, which wins over the import's redirect: treat it as a conflict to resolve, not as success.

Finish by checking the XML sitemap and RSS feed for every active language. Replace `en` with the language code:

```sh
LANG_CODE='en'
curl -sS "$SITE_ORIGIN/sitemap-index.xml"
curl -sS "$SITE_ORIGIN/sitemap-$LANG_CODE.xml"
curl -sS "$SITE_ORIGIN/rss-$LANG_CODE.xml"
```

The sitemap index must list each language sitemap, and the language sitemap must contain the imported public entry addresses that search engines may index. The RSS feed contains at most the 20 newest indexable published posts for its language, so check the imported posts that fall in that window rather than expecting every post. Check these paths again on the public host after DNS or proxy cutover.

## What does not carry over

- Elementor, Divi and WPBakery markup does not become equivalent Sill layouts. The scan identifies it as unsupported; rebuild those pages in Sill content or accept the loss of that layout.
- Comments do not carry over until Sill has a native comment model and [#474](https://github.com/sillcms/sill/issues/474) lands.
- Custom post types do not carry over until [#6](https://github.com/sillcms/sill/issues/6) ships per-type tables and their importer lands in [#475](https://github.com/sillcms/sill/issues/475). Do not fold them into posts or pages.
- Plugin behavior without a shipped Sill equivalent does not carry over. `wordpress-plugin-port` either maps it to a native boundary or records the gap; installing the WordPress plugin on Sill is not possible.

## Known limits

- **Escaped permalinks.** A WordPress link whose path escapes a separator, a percent sign, a query or fragment mark, a control character or an invalid byte (for example `%2F` or `%00`) is reported `unavailable` with that reason, and no redirect is written for it. Escaped UTF-8 letters in slugs are fine. Check each such address on the old site and add a redirect by hand if it matters.
- **WordPress in a subfolder.** When the exported site lives below the domain root (for example `https://example.com/news`), author, category and tag archive sources are still mapped as if the site were at the root. The scan report's `permalinks.notices` and the import report's `permalink_notices` say so; check those archive redirects by hand. Post, page and attachment sources come from each object's own link and keep the folder.
- **Scans made before permalink mappings.** A scan finished before Sill kept WordPress permalinks has no `permalinks.objects`, so an import started from it writes no redirects. Its import report says so in `permalink_notices`; scan the export again and import from the new scan. Older reports answer empty arrays for the newer fields.

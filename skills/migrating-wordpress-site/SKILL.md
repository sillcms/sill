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

This skill covers the WXR route. Direct WordPress database access is a separate unmerged importer source tracked in [#473](https://github.com/sillcms/sill/issues/473), so do not ask for or use WordPress database credentials.

## Secret boundaries

- Never read `wp-config.php`, a database connection string, a `.env` file, an API token or a user password into the repository or the chat. Use the deployment's secret mechanism and shell environment variables.
- The WordPress users export contains password hashes. Treat the users export as a secret: keep it outside the repository, do not print or paste its contents, and pass only its file path to `sill users import`.
- Keep the Sill administrator token in an environment variable such as `SILL_TOKEN`. Do not write it to a file in the repository.

## Importer status

The WXR importer is built in slices. Before relying on a slice, read its issue and its merged pull request; an open issue means the feature is not available and the migration cannot complete with the shipped importer.

| Slice | Status to check |
| --- | --- |
| WXR scan, run checkpoints and WordPress-ID map | Shipped with [#468](https://github.com/sillcms/sill/issues/468) |
| Posts, pages, authors, categories and tags | Shipped with [#469](https://github.com/sillcms/sill/issues/469) |
| Media fetching and attachment relationships | Shipped with [#470](https://github.com/sillcms/sill/issues/470) |
| Navigation menus | Shipped with [#471](https://github.com/sillcms/sill/issues/471) |
| Permalink preservation and 301 redirects | Shipped with [#472](https://github.com/sillcms/sill/issues/472) |

A pull request that lands any of #470, #471 or #472 updates its row and its step in this skill in the same pull request.

Set these shell variables for the examples: `CMS_API` is the admin API origin (for local development, `http://localhost:8795`), `SITE_ORIGIN` is the public front-door origin (for local development, `http://localhost:8080`), `WXR_FILE` is the path to the WXR export, `WP_USERS_FILE` is the path to the users export, and `RUN_ID` is the import run id returned by the upload. Use an administrator token with the `imports:manage` capability in `SILL_TOKEN`.

## Destination

Name the destination Sill instance before you write anything, and rehearse the whole migration on a non-production instance first.

- Before step 2, confirm that `CMS_API` points at that instance.
- Before step 4, confirm the database host and name the CLI will use without printing `DATABASE_URL`, and run the CLI from the same commit as the server: any connecting command applies pending migrations first.
- When the destination already holds content, take a backup with [Backups](../../docs/guides/backups.md) before step 4.
- Stop for the owner's go-ahead before any write to a production instance.

## 1. Export the WordPress data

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

## 2. Run the scan

Upload the WXR file as multipart field `file` to `POST /api/v1/admin/imports/wordpress/wxr`:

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

When the deployment predates one of the importer slices in the status table, that part of the migration is unavailable: do not improvise it through `sill entries import` or individual entry, media, menu and redirect API writes, because those paths do not use the importer's persisted WordPress-ID map, checkpoints, retry behavior or permalink mapping. Use only behavior documented by the merged slices, and treat the migration as incomplete until every part the site needs has landed.

For a merged slice, find its command or endpoint in `GET /api/v1/openapi.json` and [docs/reference/api.md](../../docs/reference/api.md); do not guess a route from the scan route's shape. Before writing, record the adjusted entry, term, media and menu counts that [Verify the migration](#7-verify-the-migration) uses as the destination baseline. Then import the WordPress users. The CLI reads `DATABASE_URL` from its environment; provide it through the deployment's secret mechanism, not in chat:

```sh
(cd api && go run ./cmd/sill users import "$WP_USERS_FILE")
```

`WP_USERS_FILE` is the path to the users export. Run this before content execution because WXR carries authors without password hashes and the users importer skips an email that already exists. The command prints `imported <n> users` on stdout. Read stderr for users skipped because their role has no Sill equivalent, users already in Sill, and users who need a password reset because their hash cannot be stored.

Then start the content import from the finished scan. It imports authors, categories, tags, media attachments, posts, pages and navigation menus, and answers `202` with a new import run:

```sh
curl -sS -X POST \
  -H "Authorization: Bearer $SILL_TOKEN" \
  "$CMS_API/api/v1/admin/imports/wordpress/runs/$RUN_ID/import"
```

Save that run's `data.id` as `IMPORT_RUN_ID`; starting the import again for the same scan returns the same run. Poll `GET /api/v1/admin/imports/wordpress/runs/$IMPORT_RUN_ID` until `data.status` is `succeeded` or `failed`. After a failure, `POST /api/v1/admin/imports/wordpress/runs/$IMPORT_RUN_ID/retry` resumes from the checkpoint without duplicating imported objects or downloading completed attachments again.

Attachments are fetched only from public HTTP and HTTPS addresses, and every redirect target is checked by the same rule. Each imported file becomes Sill media: a post's featured image becomes its cover, and an image in an entry body gets a local `/media/` URL when it is an image whose dimensions are known. Links to other files, such as PDFs, keep their WordPress address.

An attachment that cannot be fetched (unavailable, oversized, unsupported or not on a public address), or whose alt text or caption is too long, does not stop the import. When the run succeeds, `data.import_report.media_errors` lists each one by `source_id` and `reason`; a `failed` run shows them only after a retry completes. An image that could not be imported stays in its entry as an HTML block that still points at the WordPress host, so it breaks once the old site is gone.

The importer cannot attach a failed file to entries it has already imported: `/retry` answers `409` once a run has succeeded, and a later import of the same export fetches the failed attachments again but skips the entries that already exist. For each listed attachment, upload the file in the media library and replace the image in each entry that uses it. Compare `media_errors` with the scan report before treating media migration as complete.

Each WordPress `nav_menu` term becomes a Sill menu in the site's default language, even when it has no items. Its Sill location is the WordPress menu slug normalized to a Sill slug (lowercase, other characters turned into hyphens, at most 100 bytes), not the theme location such as `primary` or `footer`: when you port the theme, map its menu locations to these slugs. Item order and parent-child structure carry over. Only published menu items with a WordPress ID are read; draft, pending, trash and auto-draft items are dropped without a report. Items for imported posts and pages link those entries, and custom links with a valid site path or HTTP(S) URL keep their label and URL.

These items are skipped and listed in `data.import_report.menu_item_errors` by `source_id`, `menu` and `reason`, without stopping the run: taxonomy, custom-post-type and archive items; items whose post or page was not imported; custom links with an empty or invalid URL; items too deep or too numerous for Sill's menu limits; and every item under a skipped parent, so one skipped item can remove a whole branch. When a menu already exists at the same location in that language, whether an editor made it or an earlier WordPress menu took the same slug, the import leaves it unchanged, skips the WordPress menu and its items, and lists it in `data.import_report.menu_errors` by `source_id`, `menu`, `location` and `reason`. The import records that decision, so a retry or a later import of the same export skips the menu again: build it by hand in the admin, using the WordPress menu as the reference.

WXR authors never carry passwords or roles. An author whose email already exists, such as one the users import above created, keeps that account. Any other author becomes a `contributor` with no password and is listed in `data.import_report.account_follow_up`: issue those people reset links, and change a role only after checking it against the WordPress site. For the other slices, use the command or endpoint their documentation names. Compare any per-item errors with the scan report before treating the import as complete.

The same import run writes permalink redirects after the content units. A mapping whose scan outcome is `kept` writes no redirect. A mapping whose outcome is `redirect` writes one exact `301` from `source_path` to `destination_path` when the destination is public and the write is safe; a retry recognizes the same rule and does not duplicate it. The import never overwrites or claims a redirect an editor owns, including one the editor changed after the import wrote it. It also refuses a source that would shadow a live entry, term archive, media file, the blog index or a broader redirect pattern, and it refuses loops and unsafe paths. Every refused mapping appears in `data.import_report.permalink_conflicts` with `kind`, `source_id`, both paths and an administrator-facing `reason`; `redirects_created` and `redirects_skipped` count writes and exact matches that were already present.

The mapper's destinations and limits are part of the scan report: category archives use the standard `/category/<slug>/` source shape and tags `/tag/<slug>/`, with category parents represented in the source path. WXR does not carry custom permalink-base settings, so a nonstandard category or tag base cannot be inferred. Author archive addresses are mapped as `/author/<slugified-login>/` to `/blog/` because WXR does not carry WordPress's author nicename and Sill has no public author archive; attachment page addresses go to the imported parent entry when the export names one, otherwise to `/blog/`. Those attachment page redirects do not rewrite file URLs under `wp-content/uploads/`: update content links through the media import instead. Plain `?p=` URLs, off-site links, missing links and unsafe source paths are `unavailable` rather than guessed.

## 5. Port the theme

Load `wordpress-theme-port` and port the theme's templates, design and behavior to `web/src/themes/`. Configure the renderer with the real `SITE_THEME` value for the new theme and exercise the port through the public front door, not only through Astro's dev server. At minimum request the home page and representative imported post and page paths through the front door:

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

- for posts and pages, each `total` minus that response's `status_counts.trash` with the scan report's `posts` and `pages` (the scan leaves out WordPress trash and auto-drafts, while the unfiltered admin list includes Sill trash);
- the category and tag `total` fields with `categories` and `tags` separately;
- the media `total` field with `media`;
- the increase in objects in the menus response's `data` array with `data.import_report.menus_created`, and `menus_created` plus `menus_skipped` with `menus`. The scan and the import count menus differently: the scan also counts a menu referenced only by draft or pending items, or by items with no WordPress ID, which the import does not read; the import also creates a menu for a `nav_menu` term with no slug, or for items that name a menu without a slug, which the scan does not count. Any other difference needs an explanation, and every entry in `menu_errors` is a menu the site does not have yet.

Then request a sample of old addresses through the Sill front door. Choose addresses from `permalinks.objects`, covering both the kept and redirect outcomes when both are present and including a category, tag, author or attachment address the mapper reports. Replace the old host with `SITE_ORIGIN` and keep the source path exactly, including the path's trailing slash:

```sh
OLD_PATH='/2024/05/example-post/'
curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' \
  "$SITE_ORIGIN$OLD_PATH"
```

For a kept permalink, require `200` and an empty redirect target. For a moved permalink, require `301` as the first status and a `redirect_url` of the imported page's correct Sill address. Do not accept a redirect chain, a redirect to the home page, or a `200` page with the wrong content as success.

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

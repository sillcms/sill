---
id: entries
sources: [admin/src/routes/_app/entries/**, admin/src/entr*.ts, admin/src/entry-list.css, admin/src/editor/**, admin/src/autosave.ts, admin/src/bulk.ts, api/internal/content/**, api/internal/httpapi/entries.go, api/internal/httpapi/drafts.go, api/internal/httpapi/revisions.go]
last-verified: 374fa0e3 2026-12-11
---
# Entries

Editors list posts and pages, search and filter them, edit one in the editor, and publish the draft so the public site shows it.

## Sub-features

- `entries-list` lists posts or pages in a table with `Stage`, `Updated by` and `Updated`, and paging.
- `entries-search` filters by title or slug.
- `entries-stage-filter` filters by stage (`Draft`, `Scheduled`, `Published`, `Private`, `Trash`) with counts.
- `entries-edit` edits title, slug, categories, tags, cover image and body; changes save to the draft on their own (`Saved to draft`).
- `entries-publish` publishes the draft of a published entry with `Publish changes`.

## How to get to it (user POV)

- Sidebar `Posts` (`/entries?type=post`) or `Pages` (`/entries?type=page`).
- A row's link (title and slug) opens the editor at `/entries/<id>`.
- The breadcrumb link `Posts` returns from the editor to the list.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline posts `Seed post one` (published) and `Seed draft` (draft).

- **List.** `vs drive open "/entries?type=post" --as editor`. Heading `Posts`, `2 entries`, rows `Seed post one /seed-post-one` (Published) and `Seed draft /seed-draft` (Draft).
- **Search.** `vs drive fill --role searchbox --name "Search posts" --value "post one"`, `vs drive press --key Enter`, then `vs drive expect --role link --name "Seed draft /seed-draft" --absent` and `vs drive expect --role link --name "Seed post one /seed-post-one"`.
- **Stage filter.** `vs drive click --role button --name Stage`. The `Stage` menu lists `Any stage`, `Draft`, `Published` and the other stages, each with a count; `vs drive snapshot --path entries/stage-menu.aria.yml` records them. `vs drive press --key Escape` closes it.
- **Edit.** `vs drive click --role link --name "Seed post one /seed-post-one"`. Heading `Edit post`, textbox `Title` holds `Seed post one`. `vs drive fill --role textbox --name Title --value "Seed post one, edited"`; The header shows `Saved to draft` (check it in a snapshot: `vs drive expect --text "Saved to draft"` finds a hidden copy first and times out). `Publish changes` becomes enabled; the next step's `click` waits for that and fails after `--timeout` if it stays disabled.
- **Publish.** `vs drive click --role button --name "Publish changes"`, then wait 3 seconds. Cross-check through the front door: `vs drive http GET /blog/seed-post-one/` returns status 200 and `"title":"Seed post one, edited"`.
- **Restore.** `vs drive fill --role textbox --name Title --value "Seed post one"`, `vs drive click --role button --name "Publish changes"`, wait 3 seconds, then `vs drive http GET /blog/seed-post-one/` has `"title":"Seed post one"`. If it still has the edited title with `"rendered":false`, the purge has not landed yet: wait 3 more seconds and request again.
- **Proof.** `vs drive snapshot --path entries/editor.aria.yml` and `vs drive shot --path entries/editor.png` after Edit; the `http` output after Publish (`--out entries/public.json`).

## Gotchas

- Search applies on Enter or blur, not while typing.
- Posts are served at `/blog/<slug>/`; pages at `/<slug>/`; the page with slug `home` is `/`.
- `Publish changes` stays disabled until the draft differs from the published version. `expect` passes on a disabled button (it only checks visibility); the `click` is what waits for it to be enabled.
- Publishing purges the page's cache entry after the publish debounce (`DEPLOY_DEBOUNCE`, 1 second under `vs`). Wait 2 to 3 seconds after `Publish changes` before the `http GET`, or it can return the cached old title.

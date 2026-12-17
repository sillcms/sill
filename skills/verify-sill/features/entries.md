---
id: entries
sources: [admin/src/routes/_app/entries/**, admin/src/entr*.ts, admin/src/entry-list.css, admin/src/editor/**, admin/src/autosave.ts, admin/src/bulk.ts, admin/src/review.ts, admin/src/review-screen.*, admin/src/pt/diff.*, admin/src/nav.ts, api/internal/content/**, api/internal/httpapi/entries.go, api/internal/httpapi/drafts.go, api/internal/httpapi/revisions.go, api/internal/httpapi/reviews.go]
last-verified: 5bbd55de 2026-12-14
---
# Entries

Editors list posts and pages, search and filter them, edit one in the editor, review a draft against the published version, and publish the draft so the public site shows it.

## Sub-features

- `entries-list` lists posts or pages in a table with `Stage`, `Updated by` and `Updated`, and paging.
- `entries-search` filters by title or slug.
- `entries-stage-filter` filters by stage (`Draft`, `Scheduled`, `Published`, `Private`, `Trash`) with counts.
- `entries-edit` edits title, slug, categories, tags, cover image and body; changes save to the draft on their own (`Saved to draft`).
- `entries-publish` publishes the draft of a published entry with `Publish changes`.
- `entries-review` compares a draft in review with the published version, marks changed fields and body text inline, and approves it or requests changes.

## How to get to it (user POV)

- Sidebar `Posts` (`/entries?type=post`) or `Pages` (`/entries?type=page`).
- A row's link (title and slug) opens the editor at `/entries/<id>`.
- The editor's review state badge opens the review screen at `/entries/<id>/review`.
- The breadcrumb link `Posts` returns from the editor to the list; on the review screen the entry title returns to the editor.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline posts `Seed post one` (published) and `Seed draft` (draft).

- **List.** `vs drive open "/entries?type=post" --as editor`. Heading `Posts`, `2 entries`, rows `Seed post one /seed-post-one` (Published) and `Seed draft /seed-draft` (Draft).
- **Search.** `vs drive fill --role searchbox --name "Search posts" --value "post one"`, `vs drive press --key Enter`, then `vs drive expect --role link --name "Seed draft /seed-draft" --absent` and `vs drive expect --role link --name "Seed post one /seed-post-one"`.
- **Stage filter.** `vs drive click --role button --name Stage`. The `Stage` menu lists `Any stage`, `Draft`, `Published` and the other stages, each with a count; `vs drive snapshot --path entries/stage-menu.aria.yml` records them. `vs drive press --key Escape` closes it.
- **Edit.** `vs drive click --role link --name "Seed post one /seed-post-one"`. Heading `Edit post`, textbox `Title` holds `Seed post one`. `vs drive fill --role textbox --name Title --value "Seed post one, edited"`; The header shows `Saved to draft` (check it in a snapshot: `vs drive expect --text "Saved to draft"` finds a hidden copy first and times out). `Publish changes` becomes enabled; the next step's `click` waits for that and fails after `--timeout` if it stays disabled.
- **Review.** After the Edit step, send the draft with `vs drive api POST "/api/v1/admin/entries/<id>/review" --as editor --body "{\"reviewer_id\":\"<admin user id>\",\"note\":\"\"}"`; `<id>` is in the editor URL and the admin user id comes from `vs drive api GET /api/v1/admin/users --out entries/users.json`. `vs drive open "/entries/<id>/review" --as admin`: heading `Review: Seed post one, edited`, state `In review`, reviewer `Verify admin`, the Title card says `Changed` and marks `, edited` inside `ins` with no `del`, and the Body card has no marks, because the Edit step changed only the title. Record that with `vs drive snapshot --path entries/review.aria.yml`. `vs drive click --role button --name Approve`, then the state reads `Approved`; record it with `vs drive snapshot --path entries/review-approved.aria.yml`. Then `vs drive click --role link --name "Open editor"` returns to the editor for the Publish step.
- **Publish.** `vs drive click --role button --name "Publish changes"`, then wait 3 seconds. Cross-check through the front door: `vs drive http GET /blog/seed-post-one/` returns status 200 and `"title":"Seed post one, edited"`.
- **Restore.** `vs drive fill --role textbox --name Title --value "Seed post one"`, `vs drive click --role button --name "Publish changes"`, wait 3 seconds, then `vs drive http GET /blog/seed-post-one/` has `"title":"Seed post one"`. If it still has the edited title with `"rendered":false`, the purge has not landed yet: wait 3 more seconds and request again.
- **Proof.** `vs drive snapshot --path entries/editor.aria.yml` and `vs drive shot --path entries/editor.png` after Edit; the `http` output after Publish (`--out entries/public.json`).

## Gotchas

- Search applies on Enter or blur, not while typing.
- Posts are served at `/blog/<slug>/`; pages at `/<slug>/`; the page with slug `home` is `/`.
- `Publish changes` stays disabled until the draft differs from the published version. `expect` passes on a disabled button (it only checks visibility); the `click` is what waits for it to be enabled.
- Publishing purges the page's cache entry after the publish debounce (`DEPLOY_DEBOUNCE`, 1 second under `vs`). Wait 2 to 3 seconds after `Publish changes` before the `http GET`, or it can return the cached old title.
- The review state badge in the entry list is a state label, not a link; the editor badge is the link.
- A draft with no published version has no comparison on the review screen, so its fields and body are deliberately unmarked.
- After a draft is approved its Approve button is gone; Request changes remains while the reviewer may still take the approval back. If the entry or its terms change after the screen loaded, Approve can answer 409 and the screen's Reload button is the recovery path.

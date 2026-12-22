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
- **Mobile details sheet.** At 390 px and 320 px, open the editor's More menu, then SEO. Expect a modal dialog named `Entry details`, with all four panel tabs visible and an unobscured 44 px Close panel button. Scroll to the bottom: the tabs and close control stay reachable. Tab repeatedly: focus stays inside. Escape and Close panel both close the sheet and return focus to More. Opening and closing the Share image picker closes only that nested dialog, not the details sheet.
- **Phone section sheet.** In the same Chromium page, set the viewport to 390 px with Playwright over the stack's CDP port (not only `shot --mobile`, which reverts it), open a page for editing and press `Visual`. Click a section in the preview frame; the section fields open in the lower sheet. `vs drive click --role button --name "Close section fields"` closes it and focus is the preview frame. Select the section again, focus a field in the sheet, then `vs drive press --key Escape`: only the sheet closes and focus is again the preview frame. `vs drive` cannot search inside the frame or read focus there, so use Playwright for the click and both focus assertions. Proof: `vs drive shot --path entries/phone-section-sheet.png` while the sheet is open and a snapshot after each close.
- **Panel state.** With content writes intercepted, enter an unsaved SEO description, resize from phone to desktop and back, then close and reopen the panel. The description and its DOM node remain intact. On desktop, focusing the title must not close the docked panel; Close panel and Show side panel still work.
- **Popover on the page.** On a page whose body has a hero with an image and a button, press Visual, then click the button inside the preview frame (`vs drive` finds nothing in frames: use Playwright over the stack's Chromium port). Expect a dialog named `Button` with `Button text` and `Button link`, focus in the first. Escape changes nothing and puts focus back on the button in the page. Save changes both; compare `body` from `api GET` with the same edit made in the form. The image opens `Image` with `Alternative text`. At 390 px the dialog fills the bottom sheet.
- **Typing on the page.** Same page and Playwright setup. In Visual at 1440 px, click a heading in the frame and type: the `Heading` field in the form follows each key. Wait 3 seconds: the caret stays. Enter ends it and keeps the text. Type in the form's field: the page follows before any request. An FAQ question takes spaces and stays closed. At 390 px a click focuses the form's field instead. In a multi-line field (the hero's `Subheading`), type Enter, a blank line and a paste with line breaks: the form's field holds the text a textarea would after the same keys.
- **Undo in Visual.** Type in the heading on the page with a pause in the middle, then press Ctrl+Z (Cmd+Z on a Mac): the page and the form both go back to the text before the click, in one step. The same holds after Enter, after Escape, with focus on a button of the preview's bar, and with the bar's `Undo` button; `Redo` and Ctrl+Shift+Z bring the text back. In the form's `Subheading` the shortcut undoes only that field.
- **Card drawings.** In Form, collapse a section card: it shows a small theme drawing of that section, also with Live preview off.
- **Editor confirmations.** Use synthetic working-draft/revision responses and intercept all content writes. Discard draft changes opens an alertdialog explaining that the published version stays live. A revision restore with unsaved edits opens `Replace unsaved changes?`. Keep editing in either dialog sends no discard/restore request and preserves form values. A failed action keeps its dialog open and re-enables the controls. Neither path opens a native browser confirmation.
- **Date/time picker.** On a draft, open Schedule from Publish options (phone: Details, then the publish-date control). Publish at opens a Monday-first calendar with the selected day focused. Arrow keys, Home, End and Page Up/Down move focus; Enter selects. Editing Time updates the trigger. Escape closes only the picker and returns focus to Publish at. Verify at 320 px and 390 px, including dark mode. With schedule writes intercepted, check the posted UTC instant in Jerusalem, New York and UTC, and with a profile time zone different from the browser's. Empty/past times and skipped/repeated daylight-saving times send no request. A failed schedule keeps the form and its selection open. The picker explicitly uses the site's configured clock from `/site`, falling back to the profile clock and then the browser while that response is unavailable.
- **Scheduled working draft.** Intercept every content write, including autosaves with query strings. A published entry with saved changes has a Working draft notice with Schedule changes; a non-publisher sees no scheduling controls. Scheduling and rescheduling use POST `/entries/:id/draft/schedule`, never POST `/status`. A failed write keeps the selection and dialog open. Success leaves the status Published and shows Changes go live in the site clock. Reschedule pre-fills `draft_publish_at`, not the original publication date. Cancel schedule opens an alertdialog: Keep schedule sends no request; confirm uses DELETE `/entries/:id/draft/schedule` and preserves the draft, title and published status. Failure keeps the dialog open for retry. After success, focus returns to Schedule changes. A `draft_needs_review` notice says publication is paused, not that the changes will automatically go live. Check 1440 px, 390 px and 320 px in light/dark. Do not copy the export's claim that later edits automatically join the scheduled change: the API requires review/rescheduling after edits.

## Gotchas

- Search applies on Enter or blur, not while typing.
- Posts are served at `/blog/<slug>/`; pages at `/<slug>/`; the page with slug `home` is `/`.
- `Publish changes` stays disabled until the draft differs from the published version. `expect` passes on a disabled button (it only checks visibility); the `click` is what waits for it to be enabled.
- Publishing purges the page's cache entry after the publish debounce (`DEPLOY_DEBOUNCE`, 1 second under `vs`). Wait 2 to 3 seconds after `Publish changes` before the `http GET`, or it can return the cached old title.
- The review state badge in the entry list is a state label, not a link; the editor badge is the link.
- A draft with no published version has no comparison on the review screen, so its fields and body are deliberately unmarked.
- After a draft is approved its Approve button is gone; Request changes remains while the reviewer may still take the approval back. If the entry or its terms change after the screen loaded, Approve can answer 409 and the screen's Reload button is the recovery path.

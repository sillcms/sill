---
id: comments
sources: [admin/src/routes/_app/comments.tsx, admin/src/comments*, admin/src/nav.ts, admin/src/shell/Shell.tsx, admin/src/settings.ts, admin/src/routes/_app/settings/index.tsx, admin/src/editor/Details.tsx, admin/src/editor/form.ts, api/internal/comments/**, api/internal/httpapi/comments.go]
last-verified: f6264ff5 2026-12-27
---
# Comments

Editors moderate what visitors write under entries: pending, approved, spam and trash comments, the comments settings and one entry's closed comments.

## Sub-features

- `comments-list` shows rows with the writer, the start of the text, the entry and the time, in tabs for pending, approved, spam and trash.
- `comments-filters` filters by language, entry and exact email; the email never enters the address bar.
- `comments-pending-count` shows the number of pending comments beside Comments in the sidebar and refreshes it after a write.
- `comments-moderate` approves, marks as spam or moves to trash one comment or the selected rows of the present page, and reloads with the filters kept after a 409.
- `comments-detail` shows the full text as text with line breaks, the writer's address, entry and time, and the first comment of a reply; an approved reply under a first comment that is not approved says why it is hidden.
- `comments-delete-email` deletes every comment from one address after a confirmation that counts each state and says there is no undo.
- `comments-settings` turns comments on in Settings → Editorial, picks the public content types and stores blocked words one per line.
- `comments-entry-close` closes comments on one entry from the editor's details when comments are on for its type.

## How to get to it (user POV)

- Sidebar `Comments` (`/comments`), beside the entry types, for people with `comments:moderate`.
- A row's name and excerpt, or its actions menu's `Open`, opens the comment in the side dialog.
- `Settings → Editorial` holds the Comments settings.
- The entry editor's details hold `Close comments` when comments are on for the entry's type.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The baseline has no comments because the public form is not built yet; seed comments directly in the stack's database first. For the checks below use three pending comments on `Seed post one`, one approved root comment, one approved reply to it, and one approved reply to the pending root comment. Use made-up names and `example.com` addresses. Turn comments on for posts in Settings → Editorial.

- **Open.** `vs drive open /comments --as editor`. Heading `Comments`, tabs `Pending`, `Approved`, `Spam` and `Trash`, the sidebar link `Comments 3`, and rows with the three pending names. Proof: `vs drive shot --path comments/list.png` and again with `--mobile`; at 390 px the rows stack and the page does not scroll sideways.
- **Capability.** `vs drive open /comments --as author` shows `Your role cannot moderate comments.` and the sidebar has no `Comments` link. `vs drive api GET /api/v1/admin/comments --as author` answers 403.
- **Email filter.** Fill the input `Exact email` with one seeded address and press Enter. The rows narrow to that address, but the page address keeps only `tab`, `page` and any language or entry filter: it never contains `email` or the address. Clear the field and press Enter to return.
- **Bulk approve.** On Pending, `vs drive click --role checkbox --name "Select all on this page"`, then `vs drive click --role button --name Approve`. The status says `3 comments approved.`, the rows leave Pending and the sidebar count drops by three. Cross-check: `vs drive api GET "/api/v1/admin/comments?state=approved&limit=10" --as editor` lists them.
- **409.** Tick a row, change that comment's `version` or state in the database as another moderator would, and approve it. The screen says `A comment changed while you worked. The list was reloaded.`, keeps the active filters and shows the comment's new state.
- **Detail.** On Approved, click a reply row. The side dialog shows the full text with its line breaks, name, email, entry link and time, then the first comment. For the reply whose first comment is still pending it also shows `Hidden, because the comment it answers is not approved`. Proof: `vs drive shot --path comments/detail.png` and again with `--mobile`.
- **Delete by address.** From a row's actions choose `Delete everything from this address…`. The confirmation names the total and the count in every state and says `There is no undo.`; its destructive button reads `Delete everything from this address (N comments)`. Cancel once and confirm once: `vs drive api GET "/api/v1/admin/comments?state=trash&limit=100" --as editor` no longer lists that address in any state.
- **Settings.** As admin open `/settings/editorial`. The Comments card has `Allow visitor comments`, one checkbox per public content type, the hint `Approved comments show on the site. The form for visitors follows in a later version.` and `Blocked words`. Turn comments on, tick Posts, enter one word per line and `Save changes`; a reload keeps them. Proof: desktop and mobile shots.
- **Entry option.** Open `Seed post one` as editor. In details, `Close comments` shows only while comments are on for posts. Switch it on, wait for `Saved to draft`, reload and publish or discard the draft as the check requires. Proof: desktop and mobile shots with the phone details opened.
- **Keyboard.** Using only Tab, arrows, Enter, Space and Escape: reach the tabs and filters, open a row, close its dialog, tick a row and use its action. Focus lands on the next row, or on the tab when the list is empty, after the row leaves the tab.

## Gotchas

- The exact email filter is component state on purpose. Do not "fix" its absence from the page address or history.
- The selection covers only the current page. Changing a tab, page or filter clears it.
- A reply thread is one level deep; the first comment means the root `parent_id`, not another reply.
- The sidebar count is a one-row list request whose `total` is the count; do not replace it with a polling loop.
- Comments settings are off by default. If `Close comments` is missing, first save Settings → Editorial with comments enabled for the entry's type.

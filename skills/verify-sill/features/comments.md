---
id: comments
sources: [admin/src/routes/_app/comments.tsx, admin/src/comments*, admin/src/nav.ts, admin/src/shell/Shell.tsx, admin/src/settings.ts, admin/src/routes/_app/settings/index.tsx, admin/src/editor/Details.tsx, admin/src/editor/form.ts, api/internal/comments/**, api/internal/httpapi/comments.go, api/internal/sitecache/frontdoor.go, web/src/components/CommentForm.astro, web/src/components/EntryComments.astro, web/src/pages/_comment-form.astro, web/src/pages/_comment-sent.astro]
last-verified: f6264ff5 2026-12-27
---
# Comments

Visitors write comments under open entries, and editors moderate what they write: pending, approved, spam and trash comments, the comments settings and one entry's closed comments.

## Sub-features

- `comments-list` shows rows with the writer, the start of the text, the entry and the time, in tabs for pending, approved, spam and trash.
- `comments-filters` filters by language, entry and exact email; the email never enters the address bar.
- `comments-pending-count` shows the number of pending comments beside Comments in the sidebar and refreshes it after a write.
- `comments-moderate` approves, marks as spam or moves to trash one comment or the selected rows of the present page, and reloads with the filters kept after a 409.
- `comments-detail` shows the full text as text with line breaks, the writer's address, entry and time, and the first comment of a reply; an approved reply under a first comment that is not approved says why it is hidden.
- `comments-delete-email` deletes every comment from one address after a confirmation that counts each state and says there is no undo.
- `comments-settings` turns comments on in Settings → Editorial, picks the public content types and stores blocked words one per line.
- `comments-visitor-links` links **Leave a comment** below an open entry's comments and **Reply** at each approved first comment, only while the type allows comments and the entry is open.
- `comments-visitor-form` accepts a comment without JavaScript, refuses bad input with the typed values kept, stores spam behind the same thank-you page, and stores one copy of a repeated send.
- `comments-visitor-privacy` keeps the writer's address out of the public page, the address bar and the logs, and never caches the form or its answer.
- `comments-entry-close` closes comments on one entry from the editor's details when comments are on for its type.

## How to get to it (user POV)

- Sidebar `Comments` (`/comments`), beside the entry types, for people with `comments:moderate`.
- A row's name and excerpt, or its actions menu's `Open`, opens the comment in the side dialog.
- `Settings → Editorial` holds the Comments settings.
- The entry editor's details hold `Close comments` when comments are on for the entry's type.
- On the public site an open entry's comments end in **Leave a comment**, and each approved first comment has **Reply**.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Turn comments on for posts in Settings → Editorial first. Create and publish a second post named `Comment checks`: the visitor form allows 10 requests per address and entry in 15 minutes, and the walk below spreads its form requests over the two posts. The baseline has no comments; write the first one through the public form in the visitor checks below, waiting at least 3 seconds after each form opens before sending it, and seed the rest directly in the stack's database. For the moderation checks use three pending comments on `Seed post one`, one approved root comment, one approved reply to it, and one approved reply to the pending root comment. Use made-up names and `example.com` addresses.

- **Visitor link.** `vs drive open /blog/seed-post-one/ --site --as signed-out --no-js`. Under the comments heading, before any comment exists, the link **Leave a comment** is present and no **Reply** link is. The comment controls do not depend on JavaScript. Proof: `vs drive shot --path comments/entry-links.png` and again with `--mobile`.
- **Visitor write.** Follow **Leave a comment**. The form keeps the site's layout and direction, has `Name`, `Email` and `Comment`, says the email is not published and that a moderator reads every comment, and sending it does not run JavaScript. Fill `Name` with a made-up name, `Email` with an `example.com` address and `Comment` with a text, then choose **Send comment**. The answer is `/_comments/<entry>/sent`, heading **Thank you**, with the same text as a spam send. Cross-check: `vs drive api GET "/api/v1/admin/comments?state=pending&limit=10" --as editor` lists it, and the public entry page does not show it yet. Proof: desktop and mobile shots of the form and the thank-you page.
- **Refused input.** Open the form of `Comment checks`, use a valid name and address, make `Comment` only the direction control U+202A and send. The browser sees a filled field, while the server strips the control and answers 422 (check it in the renderer log or with a direct `fetch`); the page keeps the typed email and comment, the error summary is at the top, each field error is tied by `aria-describedby`, and focus or the first error link reaches the field. Nothing is added in Pending.
- **Approve and reply.** In `/comments` approve the first visitor comment. Back on the public entry it appears under `1 comment`, with **Leave a comment** below and **Reply** on it. Follow **Reply**: the form heading is **Reply to a comment** and quotes the first comment. Send a reply, approve it in the admin, reload the entry and see it nested one level under the first comment. The reply has no **Reply** link of its own.
- **Spam looks the same.** Send the form of `Comment checks` with more than two links or a blocked word. The browser lands on the same thank-you page; in the admin the comment is in Spam, not Pending. Repeat the same send: the state and count do not change, and the thank-you page is the same.
- **Closed entry.** Close comments on `Seed post one` in the editor and publish. Reload the public entry: approved comments remain, while **Leave a comment** and **Reply** are gone. `vs drive http GET /_comments/<entry>/new` answers 404. Reopen the entry or use another open entry for later checks.
- **Never cached.** On `Comment checks`, `vs drive http GET /_comments/<entry>/new --out comments/form-get.json` reports `"cache-control":"no-store"` and `"rendered":true` on every repeat; a `POST` answer also carries `no-store` and never writes the writer's name, address, text or token to `web.log` or `api.log` (search both logs, redacting the values in evidence).
- **Open.** `vs drive open /comments --as editor`. Heading `Comments`, tabs `Pending`, `Approved`, `Spam` and `Trash`, the sidebar link `Comments 3`, and rows with the three pending names. Proof: `vs drive shot --path comments/list.png` and again with `--mobile`; at 390 px the rows stack and the page does not scroll sideways.
- **Capability.** `vs drive open /comments --as author` shows `Your role cannot moderate comments.` and the sidebar has no `Comments` link. `vs drive api GET /api/v1/admin/comments --as author` answers 403.
- **Email filter.** Fill the input `Exact email` with one seeded address and press Enter. The rows narrow to that address, but the page address keeps only `tab`, `page` and any language or entry filter: it never contains `email` or the address. Clear the field and press Enter to return.
- **Bulk approve.** On Pending, `vs drive click --role checkbox --name "Select all on this page"`, then `vs drive click --role button --name Approve`. The status says `3 comments approved.`, the rows leave Pending and the sidebar count drops by three. Cross-check: `vs drive api GET "/api/v1/admin/comments?state=approved&limit=10" --as editor` lists them.
- **409.** Tick a row, change that comment's `version` or state in the database as another moderator would, and approve it. The screen says `A comment changed while you worked. The list was reloaded.`, keeps the active filters and shows the comment's new state.
- **Detail.** On Approved, click a reply row. The side dialog shows the full text with its line breaks, name, email, entry link and time, then the first comment. For the reply whose first comment is still pending it also shows `Hidden, because the comment it answers is not approved`. Proof: `vs drive shot --path comments/detail.png` and again with `--mobile`.
- **Delete by address.** From a row's actions choose `Delete everything from this address…`. The confirmation names the total and the count in every state and says `There is no undo.`; its destructive button reads `Delete everything from this address (N comments)`. Cancel once and confirm once: `vs drive api GET "/api/v1/admin/comments?state=trash&limit=100" --as editor` no longer lists that address in any state.
- **Settings.** As admin open `/settings/editorial`. The Comments card has `Allow visitor comments`, one checkbox per public content type, the hint `Approved comments show on the site. Visitors write them in a form linked below each open entry; every comment waits for a moderator.` and `Blocked words`. Turn comments on, tick Posts, enter one word per line and `Save changes`; a reload keeps them. Proof: desktop and mobile shots.
- **Entry option.** Open `Seed post one` as editor. In details, `Close comments` shows only while comments are on for posts. Switch it on, wait for `Saved to draft`, reload and publish or discard the draft as the check requires. Proof: desktop and mobile shots with the phone details opened.
- **Keyboard.** Using only Tab, arrows, Enter, Space and Escape: reach the tabs and filters, open a row, close its dialog, tick a row and use its action. Focus lands on the next row, or on the tab when the list is empty, after the row leaves the tab.

## Gotchas

- The exact email filter is component state on purpose. Do not "fix" its absence from the page address or history.
- The selection covers only the current page. Changing a tab, page or filter clears it.
- A reply thread is one level deep; the first comment means the root `parent_id`, not another reply.
- The sidebar count is a one-row list request whose `total` is the count; do not replace it with a polling loop.
- Comments settings are off by default. If `Close comments` is missing, first save Settings → Editorial with comments enabled for the entry's type.
- The form and thank-you page are server-owned under `/_comments/`; an entry cannot take that namespace. They are intentionally absent in static mode unless `PUBLIC_INTERACTIVE_ORIGIN` is configured.
- The same thank-you page is the proof of a send, not of acceptance: spam and a repeated send look exactly the same to the visitor.

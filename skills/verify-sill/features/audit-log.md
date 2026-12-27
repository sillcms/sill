---
id: audit-log
sources: [admin/src/routes/_app/settings/audit-log.tsx, admin/src/audit-log.ts, admin/src/audit-actions.ts, admin/src/nav.ts, admin/src/shell/search.ts, api/internal/httpapi/audit.go, api/internal/httpapi/audit_routes.go]
last-verified: 2026-12-26
---
# Audit log

Administrators read every successful write in the admin, newest first, filter it and download the same rows as CSV.

## Sub-features

- `audit-rows` lists when a write happened, who made it, plain-words what happened, the object, how it was made and a repeated-change count.
- `audit-filters` filters by person, action, kind, object text and dates, with the filters in the address.
- `audit-load-more` reads older rows with the cursor.
- `audit-export` downloads the filtered rows as CSV.
- `audit-duplicate-people` adds the email, or the short id without `users:manage`, when two people the page knows share a name, in rows, picker options and a picked person's chip.
- `audit-denied` shows a missing-permission page to people without `audit:read` and keeps the item out of their navigation.

## How to get to it (user POV)

- Sidebar `Audit log` under `Settings`, the command search, the `Open audit log` link on `Security`, or `/settings/audit-log`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The baseline seed has already written entries, terms, a menu and a redirect through the admin API.

- **Open.** `vs drive open /settings/audit-log --as admin`. Heading `Audit log`; rows include `Published an entry`, `Created a term`, `Saved a menu` and `Created a redirect`, with `Verify admin` in `Who` and `Admin` in `How`.
- **Filter.** `vs drive fill --role searchbox --name "Filter by object" --value about`, `vs drive press --key Enter`. The address has `item=about`, rows name `About`, and rows naming `Seed post one` are absent.
- **Load more.** If `Load more` is present, `vs drive click --role button --name "Load more"` adds older rows without removing the first ones.
- **Export.** `vs drive click --role button --name "Download CSV"` starts the download without an error; `vs drive api GET /api/v1/admin/audit-log/export --out audit-log/export.csv` answers the CSV itself, since the browser download cannot be captured.
- **Security link.** `vs drive open /security --as admin`; `vs drive click --role link --name "Open audit log"` reaches `/settings/audit-log`.
- **Denied.** `vs drive open /settings/audit-log --as editor`. The page shows `Only administrators can read the audit log.` and no table.
- **Proof.** `vs drive shot --path audit-log/list.png` after Open; `vs drive shot --path audit-log/list-mobile.png --mobile` after Open.

The recipe changes nothing.

## Gotchas

- Seed writes share the administrator. For the person filter to mean something, first write as another user, e.g. `vs drive api POST /api/v1/admin/entries --as editor --body '{"type":"post","title":"Probe","slug":"probe","status":"draft","lang":"en"}'`, open the log again as admin, click `combobox "Filter by person"` and pick the editor.
- The CSV is capped by the server at the newest 10,000 matching rows; the screen states that cap because the list answer has no total. It ends with `actor_id` and `impersonator_id`.
- Two people with one name show their emails to an administrator. To set that state, give two baseline users the same name with `PATCH /api/v1/admin/session` through `vs drive api`, then write once as each. Picking one keeps the email in the chip and in the remove button's name; the unit tests cover the short ids of a reader without `users:manage`.

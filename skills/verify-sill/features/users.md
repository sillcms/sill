---
id: users
sources: [admin/src/routes/_app/users.tsx, admin/src/users.ts, admin/src/roles.ts, admin/src/roles-ui.tsx, admin/src/capabilities.ts, api/internal/auth/**, api/internal/httpapi/users.go, api/internal/httpapi/roles.go, api/internal/cli/users*.go]
last-verified: 2c307170 2026-12-25
---
# Users and roles

Administrators see every user with their role and start date, and change a role after a confirmation that warns the user is signed out. On the `Roles` tab they make, copy, change and delete roles of their own. Other roles are refused the screen.

## Sub-features

- `users-list` lists users with name, email, `Role` and `Since`; your own row says `(you)` and has no role control.
- `users-role-change` changes another user's role through the `Role of <name>` control and the `Change this role?` confirmation.
- `users-roles` lists every role on the `Roles` tab with what it may do and how many people have it. `New role` makes one, and the row menu has `Edit…`, `Copy…` and `Delete…`; a built-in role has only `Copy…`. The copy of a role that has to use two-step verification says that the copy doesn't.
- `users-custom-role` gives someone a role of the site's own. They get the screens and buttons that its permissions allow, and a change of the role counts from their next click.
- `users-denied` shows `Only administrators can manage users.` to editors and authors.
- `users-two-factor-reset` offers `Reset two-step verification…` in the row menu of anyone else with a second step. It asks for your own password; a wrong one keeps the dialog open with `Wrong password`. A user whose two-step secret no server key opens is marked `Two-step codes stopped working`, and only then does your own row offer it too.
- `users-two-step-missing` filters the list to people without a second step, and offers `Send two-step reminder` in their row menu once in 24 hours.
- `users-email-mark` says in `Status` that mail to the address came back or was marked as spam, with a link to that mark on the email screen. To see it, follow `Returned mail` in [email.md](email.md) for a mail to `editor@verify.test`, such as the two-step reminder.
- `users-signed-out` sends a signed-out visitor to `/login?redirect=…`.

## How to get to it (user POV)

- Sidebar `Users` under `Settings` (administrators only), or `/users`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline users `Verify admin`, `Verify editor`, `Verify author`.

- **Open.** `vs drive open /users --as admin`. Heading `Users`, rows for all three, `Verify admin (you)` with `Another administrator can change your role.`
- **Change a role.** `vs drive select --role combobox --name "Role of Verify author" --option Contributor`. Dialog `Change this role?` says `Verify author goes from Author to Contributor.` `vs drive click --role button --name "Change role"`. Cross-check: `vs drive api GET /api/v1/admin/users` shows `author@verify.test` with `"role":"contributor"`.
- **Restore.** The same two steps with `--option Author`; the API shows `"role":"author"`.
- **Make a role.** `vs drive open "/users?tab=roles" --as admin`; `vs drive click --role button --name "New role"`; `vs drive fill --role textbox --name "Name" --value Reviewer`; `vs drive click --role checkbox --name "Edit everyone's entries"`. `Edit their own entries` is ticked too. `vs drive click --role button --name "Create role"`. The table lists `Reviewer` with `Entries: edit everyone's`. Cross-check: `vs drive api GET /api/v1/admin/roles` ends with the key `reviewer`.
- **Use it.** Change the role of `Verify author` to `Reviewer` as above. `vs drive open "/entries?type=post" --as author` lists the entries of `Verify admin` and has no `New post` button. Open `Seed draft`, fill `Title` and wait for the autosave: the editor has `Send for review` and no `Publish`.
- **Change it while someone else does.** As admin, open `Actions for Reviewer`, `Edit…`. Save the role another way: `vs drive api PUT /api/v1/admin/roles/reviewer --as admin --body '{"label":"Reviewer","capabilities":["entries:edit_own"]}'`. `Save role` then shows `Someone else changed this role after you opened it.` and `Load their version`, which fills the form with the saved role.
- **Delete it.** `Actions for Reviewer`, `Delete…` says `Reviewer is in use` with the link `1 person` and has no delete button. Give `Verify author` the role `Author` again; the same menu item then asks `Delete the role Reviewer?`, and `Delete role` removes it.
- **Reset your own unreadable two-step setup.** Open the page as admin before making the setup unreadable, so the throwaway session already exists: `vs drive open /users --as admin`; `vs drive save-session --as admin`. Then insert a ciphertext no key opens in the throwaway database named by `vs up` (state setup, not the behavior under test): `docker exec go-laravel-postgres-1 psql -U cms -d <database> -v ON_ERROR_STOP=1 -qAtc "INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled) SELECT id, 'sealed-under-a-lost-key', '[]'::jsonb, true FROM users WHERE email='admin@verify.test';"`. `vs drive open /users --as admin` still uses that session and shows `Two-step codes stopped working` on `Verify admin (you)`. `vs drive click --role button --name "Actions for Verify admin"`; `vs drive click --role menuitem --name "Reset two-step verification…"`. Dialog `Reset your two-step verification?` has a `Your password` textbox. `vs drive fill --role textbox --name "Your password" --value wrong-password`; `vs drive click --role button --name "Reset"`; `Wrong password` is present and the dialog stays open. Then fill `verify-sill-password`, click `Reset`, and the dialog closes. Cross-check: `vs drive api GET /api/v1/admin/users --as admin` shows `"two_factor_unreadable":false` for `admin@verify.test`.
- **Remind someone.** Start the stack with `MAIL_DRIVER=log MAIL_FROM=sill@example.com vs up`; without mail the reminder answers `503`. `vs drive open "/users?secondStep=missing" --as admin`; `vs drive click --role button --name "Actions for Verify editor"`; `vs drive click --role menuitem --name "Send two-step reminder"`. `A reminder to editor@verify.test is queued.` is present, and the stack's `api.log` holds the mail. The same two clicks again show `This person already got a reminder in the last 24 hours.`
- **Reset someone's second step.** `vs drive open /account/security --as editor`; `vs drive passkey-register --name Laptop`. `vs drive open /users --as admin`; `vs drive click --role button --name "Actions for Verify editor"`; `vs drive click --role menuitem --name "Reset two-step verification…"`; `vs drive fill --role textbox --name "Your password" --value verify-sill-password`; `vs drive click --role button --name "Reset"`. `Two-step verification was reset for Verify editor.` is present, and `vs drive api GET "/api/v1/admin/users?second_step=missing" --as admin` lists `editor@verify.test`.
- **Denied to editors.** `vs drive open /users --as editor`. The page shows `Only administrators can manage users.` and no table.
- **Signed out.** `vs drive open /users --as signed-out`. The URL ends `/login?redirect=%2Fusers%3Fpage%3D1`.
- **Proof.** `vs drive snapshot --path users/list.aria.yml` after Open; `vs drive shot --path users/denied.png` after Denied.

## Gotchas

- A role change signs that user out. The next `--as author` command signs in again on its own.
- Never use a real account. Only the three `@verify.test` users exist.
- The login limit is 20 attempts per address per 15 minutes, held in the server's memory. `vs` keeps one session per role to stay under it; `vs down && vs up` resets it.

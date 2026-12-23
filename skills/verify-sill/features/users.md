---
id: users
sources: [admin/src/routes/_app/users.tsx, admin/src/users.ts, admin/src/capabilities.ts, api/internal/auth/**, api/internal/httpapi/users.go, api/internal/cli/users*.go]
last-verified: bb66ee10 2026-12-23
---
# Users and roles

Administrators see every user with their role and start date, and change a role after a confirmation that warns the user is signed out. Other roles are refused the screen.

## Sub-features

- `users-list` lists users with name, email, `Role` and `Since`; your own row says `(you)` and has no role control.
- `users-role-change` changes another user's role through the `Role of <name>` control and the `Change this role?` confirmation.
- `users-roles-help` explains `Administrator`, `Editor`, `Author` and `Contributor` under `Roles`.
- `users-denied` shows `Only administrators can manage users.` to editors and authors.
- `users-two-factor-reset` marks a user whose two-step secret no server key opens with `Two-step codes stopped working` and offers `Reset two-step verification…` in their row menu, on your own row too. Resetting your own asks for your password; a wrong one keeps the dialog open with `Wrong password`.
- `users-signed-out` sends a signed-out visitor to `/login?redirect=…`.

## How to get to it (user POV)

- Sidebar `Users` under `Settings` (administrators only), or `/users`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline users `Verify admin`, `Verify editor`, `Verify author`.

- **Open.** `vs drive open /users --as admin`. Heading `Users`, rows for all three, `Verify admin (you)` with `Another administrator can change your role.`
- **Change a role.** `vs drive select --role combobox --name "Role of Verify author" --option Contributor`. Dialog `Change this role?` says `Verify author goes from Author to Contributor.` `vs drive click --role button --name "Change role"`. Cross-check: `vs drive api GET /api/v1/admin/users` shows `author@verify.test` with `"role":"contributor"`.
- **Restore.** The same two steps with `--option Author`; the API shows `"role":"author"`.
- **Reset your own unreadable two-step setup.** Open the page as admin before making the setup unreadable, so the throwaway session already exists: `vs drive open /users --as admin`; `vs drive save-session --as admin`. Then insert a ciphertext no key opens in the throwaway database named by `vs up` (state setup, not the behavior under test): `docker exec go-laravel-postgres-1 psql -U cms -d <database> -v ON_ERROR_STOP=1 -qAtc "INSERT INTO user_totp (user_id, secret_ciphertext, recovery_code_hashes, enabled) SELECT id, 'sealed-under-a-lost-key', '[]'::jsonb, true FROM users WHERE email='admin@verify.test';"`. `vs drive open /users --as admin` still uses that session and shows `Two-step codes stopped working` on `Verify admin (you)`. `vs drive click --role button --name "Actions for Verify admin"`; `vs drive click --role menuitem --name "Reset two-step verification…"`. Dialog `Reset your two-step verification?` has a `Password` textbox. `vs drive fill --role textbox --name "Password" --value wrong-password`; `vs drive click --role button --name "Reset"`; `Wrong password` is present and the dialog stays open. Then fill `verify-sill-password`, click `Reset`, and the dialog closes. Cross-check: `vs drive api GET /api/v1/admin/users --as admin` shows `"two_factor_unreadable":false` for `admin@verify.test`.
- **Denied to editors.** `vs drive open /users --as editor`. The page shows `Only administrators can manage users.` and no table.
- **Signed out.** `vs drive open /users --as signed-out`. The URL ends `/login?redirect=%2Fusers%3Fpage%3D1`.
- **Proof.** `vs drive snapshot --path users/list.aria.yml` after Open; `vs drive shot --path users/denied.png` after Denied.

## Gotchas

- A role change signs that user out. The next `--as author` command signs in again on its own.
- Never use a real account. Only the three `@verify.test` users exist.
- The login limit is 20 attempts per address per 15 minutes, held in the server's memory. `vs` keeps one session per role to stay under it; `vs down && vs up` resets it.

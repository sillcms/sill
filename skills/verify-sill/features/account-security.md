---
id: account-security
sources: [admin/src/routes/_app/account/security.tsx, admin/src/account-security.ts, admin/src/shell/Shell.tsx, api/internal/httpapi/twofactor.go, api/internal/httpapi/passkeys.go, api/internal/settings/setup.go]
last-verified: 5bbd55de 2026-12-14
---
# Account security

A signed-in user turns an authenticator app on or off, replaces recovery codes, and adds, renames or removes passkeys. When their role requires two-step sign-in, they cannot turn it off.

## Sub-features

- `security-open` opens `/account/security` from the account menu and shows the authenticator as `Off` with `No passkeys yet.`
- `totp-enroll` rejects a wrong password as `Wrong password`; the right password shows a QR code, the setup key and ten recovery codes, and a correct authenticator code turns two-step on.
- `totp-signin` asks for the authenticator code as the second sign-in step and accepts it.
- `recovery-regenerate` replaces recovery codes after proof with a current authenticator code, shows the new set once, and returns the count to ten.
- `passkey-manage` adds a passkey, names it `Laptop`, renames it `Work laptop`, removes it, and keeps each answer after a reload.
- `totp-required` hides `Turn off` when the user's role is in the required-two-step policy.
- `setup-two-step-link` reports the setup-checklist `two_step` item done with `"link":"/account/security"`.

## How to get to it (user POV)

- Account menu `Account security`, or `/account/security` directly.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The author has not enrolled in two-step and has no passkeys. Use `<evidence>` below for the evidence root printed by `vs drive shot` or `snapshot`.

- **Open through the menu.** `vs drive open / --as author`; `vs drive click --role button --name "Account: Verify author"`; `vs drive snapshot --path account-security/account-menu.aria.yml` shows menu item `Account security`; `vs drive click --role menuitem --name "Account security"`. The page heading is `Account security`, `Status` is `Off`, and `No passkeys yet.` is present. Proof: `vs drive shot --path account-security/initial.png`.
- **Wrong enrollment password.** `vs drive click --role button --name "Turn on"`; `vs drive fill --role textbox --name "Password" --value wrong-password`; `vs drive click --role button --name "Continue"`. `Wrong password` is present and `vs drive expect --role img --name "QR code for the authenticator setup key" --absent` passes. Proof: `vs drive shot --path account-security/wrong-password.png` while the dialog is open; the password control renders dots in the image. Then `vs drive click --role button --name "Cancel"` closes the dialog.
- **Enroll.** `vs drive fill --role textbox --name "Password" --value verify-sill-password`, then `vs drive click --role button --name "Continue"` and `vs drive snapshot --path account-security/enrollment.aria.yml`. The snapshot has `Or type this setup key`, ten recovery codes, and the QR-code image. `vs drive totp` fills the current code, `vs drive click --role button --name "Verify and turn on"` turns it on, and `vs drive api GET /api/v1/admin/security/two-factor --as author --out account-security/two-factor-enabled.json` returns `"enabled":true` and ten remaining recovery codes.
- **Setup checklist.** `vs drive api GET /api/v1/admin/setup --as author` shows `"key":"two_step"`, `"done":true` and `"link":"/account/security"`.
- **Second sign-in step.** `vs drive click --role button --name "Account: Verify author"`, then `vs drive click --role menuitem --name "Sign out"`; fill `Email` with `author@verify.test`, fill `Password` with `verify-sill-password`, and `vs drive click --role button --name "Sign in"`. The form is `Two-step verification`. `vs drive totp` fills the code, `vs drive click --role button --name "Verify"` signs in, `vs drive save-session --as author` keeps that browser session for API cross-checks, and proof is `vs drive shot --path account-security/after-second-step.png`.
- **Use one recovery code.** In `<evidence>/account-security/enrollment.aria.yml`, copy the first 12-character recovery code as `<first-recovery-code>`. Sign out and enter email and password again; `vs drive click --role button --name "Use a recovery code"`; `vs drive fill --role textbox --name "Recovery code" --value <first-recovery-code>`; `vs drive click --role button --name "Verify"`, then `vs drive save-session --as author`. `vs drive api GET /api/v1/admin/security/two-factor --as author --out account-security/count-after-recovery-use.json` shows nine codes left.
- **Regenerate recovery codes.** `vs drive open /account/security`; `vs drive click --role button --name "Generate new recovery codes"`; `vs drive click --role button --name "Use an authenticator code instead"`; `vs drive totp`; `vs drive click --role button --name "Continue"`. `vs drive snapshot --path account-security/recovery-regenerated.aria.yml` shows a new ten-code set, different from the enrollment set. After `vs drive click --role button --name "Done"` and `vs drive open /account/security`, `vs drive expect --text "Save these recovery codes" --absent` passes and the API cross-check shows ten left.
- **Add and rename a passkey.** `vs drive passkey-register --name Laptop` waits until `Laptop` is listed. `vs drive click --role button --name "Rename Laptop"`; `vs drive fill --role textbox --name "Name" --value "Work laptop"`; `vs drive click --role button --name "Rename"`. `vs drive open /account/security` still lists `Work laptop`, and `vs drive api GET /api/v1/admin/security/passkeys --as author --out account-security/passkeys-renamed.json` agrees.
- **Remove the passkey.** `vs drive click --role button --name "Remove Work laptop"`; `vs drive fill --role textbox --name "Password" --value verify-sill-password`; `vs drive click --role button --name "Continue"`. `No passkeys yet.` is present after `vs drive open /account/security`, and the passkeys API returns an empty list.
- **Required role.** `vs drive api PUT /api/v1/admin/security/two-factor-policy --as admin --body '{"required_roles":["author"]}'`; `vs drive open /account/security`. The status includes `Required by your role` and `vs drive expect --role button --name "Turn off" --absent` passes.

## Gotchas

- Never take an ARIA snapshot of a dialog while a password is visible in the accessibility tree. A screenshot is safe because the password control renders dots.
- `vs drive totp` saves the setup key in the throwaway stack folder when the enrollment panel is visible. It can then fill the enrollment, sign-in or proof field; never copy that key outside the throwaway verification data.
- The server does not accept the same authenticator time step twice for one account. Save the browser session after a UI second-factor sign-in for API cross-checks; if a fresh API sign-in is unavoidable, `vs drive` retries after the time step rolls over.
- `redactValue` hides every object field named `key`, including the setup checklist's item identifiers, so do not use `--out` as the only proof of that answer; read the command output.
- Passkey registration needs a browser authenticator. `vs drive passkey-register` creates a virtual internal authenticator through CDP; it only works in the Chromium verification browser.
- This recipe leaves the author enrolled and the role policy requiring authors to use two-step. `vs down && vs up` restores the baseline.

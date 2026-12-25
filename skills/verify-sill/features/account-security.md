---
id: account-security
sources: [admin/src/routes/_app/account/security.tsx, admin/src/account-security.ts, admin/src/two-factor-policy-card.tsx, admin/src/shell/Shell.tsx, admin/src/shell/TwoStepBanner.tsx, api/internal/httpapi/twofactor.go, api/internal/httpapi/passkeys.go, api/internal/httpapi/trusted_browsers.go, api/internal/settings/setup.go]
last-verified: 5bbd55de 2026-12-14
---
# Account security

A signed-in user turns an authenticator app on, signs in with it or a recovery code, replaces recovery codes, and adds, renames or removes passkeys. When their role requires two-step sign-in, they cannot turn it off. The recipe does not drive `Turn off` or a passkey sign-in.

## Sub-features

- `security-open` opens `/account/security` from the account menu and shows the authenticator as `Off` with `No passkeys yet.`
- `totp-enroll` rejects a wrong password as `Wrong password`; the right password shows a QR code, the setup key and ten recovery codes, and a correct authenticator code turns two-step on.
- `totp-signin` asks for the authenticator code as the second sign-in step and accepts it.
- `recovery-signin` accepts one recovery code instead of the authenticator code and leaves nine.
- `recovery-regenerate` replaces recovery codes after proof with a current authenticator code, shows the new set once, and returns the count to ten.
- `passkey-manage` adds a passkey, names it `Laptop`, renames it `Work laptop`, removes it, and keeps each answer after a reload.
- `totp-required` hides `Turn off` when the user's role is in the required-two-step policy.
- `two-step-deadline` shows a banner on every screen, with the date and a link to `/account/security`, while the days to set up a second step run.
- `trusted-browser` skips the second step for 30 days on a browser where the user ticked `Don't ask again on this browser for 30 days`, lists it on `/account/security` and asks again once it is removed. The checkbox and the list show only while `/security` allows it.
- `second-step-methods` lets an administrator turn off the authenticator app or passkeys as a second step on `/security`. The last one that is on cannot be turned off.
- `setup-two-step-link` reports the setup-checklist `two_step` item done with `"link":"/account/security"`.

## How to get to it (user POV)

- Account menu `Account security`, or `/account/security` directly.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. The author has not enrolled in two-step and has no passkeys. Use `<evidence>` below for the evidence root printed by `vs drive shot` or `snapshot`.

- **Open through the menu.** `vs drive open / --as author`; `vs drive click --role button --name "Account: Verify author"`; `vs drive snapshot --path account-security/account-menu.aria.yml` shows menu item `Account security`; `vs drive click --role menuitem --name "Account security"`. The page heading is `Account security`, `Status` is `Off`, and `No passkeys yet.` is present. Proof: `vs drive shot --path account-security/initial.png`.
- **Wrong enrollment password.** `vs drive click --role button --name "Turn on"`; `vs drive fill --role textbox --name "Password" --value wrong-password`; `vs drive click --role button --name "Continue"`. `Wrong password` is present and `vs drive expect --role img --name "QR code for the authenticator setup key" --absent` passes. Proof: `vs drive shot --path account-security/wrong-password.png` while the dialog is open; the password control renders dots in the image. Then `vs drive click --role button --name "Cancel"` closes the dialog.
- **Enroll.** `vs drive click --role button --name "Turn on"`; `vs drive fill --role textbox --name "Password" --value verify-sill-password`; `vs drive click --role button --name "Continue"`; `vs drive snapshot --path account-security/enrollment.aria.yml`. The snapshot has `Or type this setup key`, ten recovery codes, and the QR-code image. `vs drive totp` fills the current code, `vs drive click --role button --name "Verify and turn on"` turns it on, and `vs drive api GET /api/v1/admin/security/two-factor --as author --out account-security/two-factor-enabled.json` returns `"enabled":true` and ten remaining recovery codes.
- **Setup checklist.** `vs drive api GET /api/v1/admin/setup --as author` shows `"key":"two_step"`, `"done":true` and `"link":"/account/security"`.
- **Second sign-in step.** `vs drive click --role button --name "Account: Verify author"`; `vs drive click --role menuitem --name "Sign out"`; `vs drive fill --role textbox --name "Email" --value author@verify.test`; `vs drive fill --role textbox --name "Password" --value verify-sill-password`; `vs drive click --role button --name "Sign in"`. The form is `Two-step verification`. `vs drive totp` fills the code, `vs drive click --role button --name "Verify"` signs in, `vs drive save-session --as author` keeps that browser session for API cross-checks, and proof is `vs drive shot --path account-security/after-second-step.png`.
- **Use one recovery code.** In `<evidence>/account-security/enrollment.aria.yml`, copy the first 12-character recovery code as `<first-recovery-code>`. `vs drive click --role button --name "Account: Verify author"`; `vs drive click --role menuitem --name "Sign out"`; `vs drive fill --role textbox --name "Email" --value author@verify.test`; `vs drive fill --role textbox --name "Password" --value verify-sill-password`; `vs drive click --role button --name "Sign in"`. Then `vs drive click --role button --name "Use a recovery code"`; `vs drive fill --role textbox --name "Recovery code" --value <first-recovery-code>`; `vs drive click --role button --name "Verify"`, then `vs drive save-session --as author`. `vs drive api GET /api/v1/admin/security/two-factor --as author --out account-security/count-after-recovery-use.json` shows nine codes left.
- **Trust the browser.** `vs drive api PUT /api/v1/admin/security/two-factor-policy --as admin --body '{"required_roles":[],"allow_trusted_browsers":true}'`. Sign out and enter the password as above; `vs drive click --role checkbox --name "Don't ask again on this browser for 30 days"`; `vs drive totp`; `vs drive click --role button --name "Verify"`. Sign out and enter the password again: the admin opens without a second step. `vs drive open /account/security` lists the browser under `Trusted browsers` with the badge `This browser`. `vs drive click --role button --name "Remove all"` shows `No trusted browsers.`, and after the next sign-out the password leads to `Two-step verification` again. Proof: `vs drive shot --path account-security/trusted-browser.png` before the removal. End signed in, with `vs drive save-session --as author`.
- **Regenerate recovery codes.** `vs drive open /account/security`; `vs drive click --role button --name "Generate new recovery codes"`; `vs drive click --role button --name "Use an authenticator code instead"`; `vs drive totp`; `vs drive click --role button --name "Continue"`. `vs drive snapshot --path account-security/recovery-regenerated.aria.yml` shows a new ten-code set, different from the enrollment set. After `vs drive click --role button --name "Done"` and `vs drive open /account/security`, `vs drive expect --text "Save these recovery codes" --absent` passes and the API cross-check shows ten left.
- **Add and rename a passkey.** `vs drive passkey-register --name Laptop` waits until `Laptop` is listed. `vs drive click --role button --name "Rename Laptop"`; `vs drive fill --role textbox --name "Name" --value "Work laptop"`; `vs drive click --role button --name "Rename"`. `vs drive open /account/security` still lists `Work laptop`, and `vs drive api GET /api/v1/admin/security/passkeys --as author --out account-security/passkeys-renamed.json` agrees.
- **Remove the passkey.** `vs drive click --role button --name "Remove Work laptop"`; `vs drive fill --role textbox --name "Password" --value verify-sill-password`; `vs drive click --role button --name "Continue"`. `No passkeys yet.` is present after `vs drive open /account/security`, and the passkeys API returns an empty list.
- **Required role.** `vs drive api PUT /api/v1/admin/security/two-factor-policy --as admin --body '{"required_roles":["author"]}'`; `vs drive open /account/security`. The status includes `Required by your role` and `vs drive expect --role button --name "Turn off" --absent` passes.
- **What counts as a second step.** `vs drive open /security --as admin`; `vs drive click --role switch --name "Authenticator app"`. The switch `Passkey` is disabled. `vs drive click --role button --name Discard --nth 0` turns the app back on.
- **Time to set it up.** `vs drive open /security --as admin`; `vs drive fill --role spinbutton --name "Days to set it up" --value 14`; `vs drive click --role switch --name Editor`; `vs drive click --role button --name Save --nth 1`. `Two-step verification rules saved.` is present. `vs drive open / --as editor` shows the region `Two-step verification` with a date in 14 days and the link `Set it up`.

## Gotchas

- Never take an ARIA snapshot of a dialog while a password is visible in the accessibility tree. A screenshot is safe because the password control renders dots.
- `vs drive totp` saves the setup key in the throwaway stack folder when the enrollment panel is visible. It can then fill the enrollment, sign-in or proof field; never copy that key outside the throwaway verification data.
- `account-security/enrollment.aria.yml` holds the setup key and the first recovery codes, and `account-security/recovery-regenerated.aria.yml` holds the new codes. `steps.log` also records the recovery code the recovery sign-in step fills. `vs drive` keeps the evidence and stack folders readable by your user only. These secrets stop working after `vs down`, but never paste them into a pull request or an issue: use the `--out` files and the screenshots as proof, and never take a screenshot while the enrollment panel or a new code set is open.
- The server does not accept the same authenticator time step twice for one account. `vs drive totp` waits for the next 30-second step when it has already filled the current one, so a call can take up to 30 seconds. Save the browser session after a UI second-factor sign-in for API cross-checks; if a fresh API sign-in is unavoidable, `vs drive` retries after the time step rolls over, and the next `vs drive totp` in the same 30 seconds can fill a code the server has already accepted, so wait for the next step first.
- `--out` files and `steps.log` replace every field named `key` with `[redacted]`, including the setup checklist's item identifiers, so do not use `--out` as the only proof of that answer; read the command output.
- Passkey registration needs a browser authenticator. `vs drive passkey-register` creates a virtual internal authenticator through CDP; it only works in the Chromium verification browser.
- This recipe leaves the author enrolled and the role policy requiring authors to use two-step. `vs down && vs up` restores the baseline.

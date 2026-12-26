---
id: theme
sources: [admin/src/routes/_app/settings/theme.tsx, admin/src/theme-form.tsx, admin/src/theme-preview.tsx, admin/src/themes.ts, api/internal/themes/**, api/internal/httpapi/themes.go, api/internal/settings/theme.go]
last-verified: 7d740492 2026-12-26
---
# Theme

Administrators choose the site's theme and its options, and see their own site in them before they save.

## Sub-features

- `theme-choose` saves a theme with its options; the live site follows.
- `theme-preview` draws the site with unsaved choices; the live site stays as it is.
- `theme-contrast` refuses an accent colour that is hard to read.
- `theme-restore` brings a theme's options back when it is chosen again.
- `theme-logo-in-use` warns before the media library deletes a logo.
- `theme-refused` keeps the screen from other roles.

## How to get to it (user POV)

- Sidebar `Settings`, then `Theme`, or `/settings/theme`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. No theme is chosen, so `Set on the server` is checked and names `Starter`.
- The name of a theme's radio is its whole card: `Business A confident company website with a home hero, content sections and a card-based blog.` Below it is `<Business>`. The theme in use has `In use` after its name: `Starter In use A clean, minimal blog or site, and the reference theme other themes copy.`

- **Logo file.** `vs drive open /media --as admin`, `vs drive upload --label Upload --file <a PNG>`, `vs drive expect --role button --name "<file name>, show details"`.
- **Open.** `vs drive open /settings/theme --as admin`. Heading `Theme`; the options card says that no theme is chosen here; the preview shows the site.
- **Contrast.** `vs drive click --role radio --name "<Business>"`, `vs drive fill --role textbox --name "Accent colour" --value "#ffdd00"`, `vs drive expect --text "Choose a darker colour"`. The preview keeps the last colour that was accepted.
- **Options.** Fill `Accent colour` with `#9b1c1c` and `Opening hours` with two lines, then `vs drive click --role button --name "Choose…"` and click the button with the file's name. The preview shows all three. Cross-check: `vs drive http GET /theme/business.9b1c1c.css` is 200, and `vs drive api GET /api/public/v1/settings` has no `theme`.
- **Save.** `vs drive click --role button --name "Save theme"`, `vs drive expect --text "Theme saved. Your site shows it in a few seconds."`. After about five seconds `vs drive open / --site` shows Business with the logo and the hours.
- **Restore.** Open the screen again, choose Starter, save, choose `<Business>`: the colour, the logo and the hours are back before a save.
- **Hidden theme.** Choose `<Business>`, fill `Accent colour` with `red`, choose Starter and save. The save goes through, the note under the button says that the new options of Business were not saved, and `<Business>` still has `red` with its error.
- **Links in the preview.** In the frame, follow a menu link and use `Search`: the address stays under `/preview/<token>/site/` and the theme stays the one on screen.
- **Preview link.** Take the address of `Open in a new tab` from a snapshot. `curl -sI <address>` has `Cache-Control: private, no-store` and `X-Robots-Tag: noindex, nofollow`. After `Sign out` in the account menu the same address answers 404.
- **Logo in use.** `vs drive open /media --as admin`, open the logo's details, `vs drive click --role button --name "Delete"`: the dialog says `The theme Business uses it (Logo).` Choose `Cancel`.
- **Refused.** `vs drive open /settings/theme --as editor`, `vs drive expect --text "Only administrators can manage settings."`.
- **Proof.** `vs drive shot --path theme/business.png` before the save, and the site at desktop and phone size after it.

The theme stays chosen until `vs down`.

## Gotchas

- The live site changes a few seconds after the toast, when the publish job has cleared the cache. A page opened right away still has the old theme.
- `vs drive shot --mobile` shows an empty preview frame, because the browser does not paint a frame that is outside the window. Scroll to it in a browser of your own to see it.
- Astro's dev toolbar shows in the preview and on the site unless `bunx astro preferences disable devToolbar` ran in `web/` before `vs up`.

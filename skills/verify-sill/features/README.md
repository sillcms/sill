# Sill verification map

The recipes `verify-sill` drives. Read this page first, then the feature file for the screen you are checking. Every command below is `skills/verify-sill/scripts/vs`, shortened to `vs`.

## Baseline

`vs up` starts every stack from the same empty database and seeds:

- users `admin@verify.test` (Administrator), `editor@verify.test` (Editor) and `author@verify.test` (Author), all with the password `verify-sill-password`;
- languages `en` (default) and `ar`;
- the published page `Home` (`/home`, served at `/`), the published page `About` (`/about`), the published post `Seed post one` (`/blog/seed-post-one/`) in the category `News`, and the draft post `Seed draft`;
- the category `News` and the tag `Release`;
- the menu `Main` at location `main` in `en`, with one item `About`;
- the redirect `/old-about` to `/about/` (301).

The seed lives in `scripts/vs.ts`. Change both together.

## Driving conventions

- Run `vs doctor` before the first drive and after any drive that failed.
- Open a screen with `vs drive open <path> --as <role>`; that is the only command that switches the browser's user. `vs drive save-session --as <role>` replaces the stored session that `api --as <role>` uses.
- Find elements by role and accessible name, exactly as the recipe writes them. Never by CSS class or position, except `--nth` where a recipe says why.
- Take names from an ARIA snapshot (`vs drive snapshot --path <file>`) when a recipe's name no longer matches. A modal dialog hides the page behind it from the accessibility tree, so a dialog's buttons are found by name alone.
- Search boxes apply their text on Enter or when they lose focus. Follow `fill` with `press --key Enter`.
- Check the public site through the front door with `vs drive http`, never through the Astro port: redirects and the page cache live in the front door.
- `vs up` starts the API with `TWO_FACTOR_ENABLED=true` and `PASSKEYS_ENABLED=true` for the localhost admin; the production defaults stay off.
- A recipe that changes the baseline undoes the change in its last step, or says that it doesn't. `vs down && vs up` restores the baseline.

## Proof and skip reporting

- Drive the screen a user drives. No test-only endpoints, and no API write in place of a UI action the recipe covers.
- Capture the action and the state after it: a snapshot or screenshot after the step, not only at the end.
- Check each write a second way: `vs drive api GET` on the admin or public API, or `vs drive http` on the front door.
- Report an entry point you did not drive as skipped, never as verified through another one.
- Open every screenshot before you count it as evidence.
- A step that fails because the app is wrong is a bug to report, not a recipe to edit. Edit the recipe only when the app changed on purpose.

## Feature file contract

Each feature file has YAML frontmatter with `id`, `sources` (globs of the files that implement it; `vs affected` reads them) and `last-verified` (commit and date of the last live run), then an H1, one paragraph on what the user sees, and these four H2s in order:

1. `Sub-features`: one line per behavior, each with a short ID.
2. `How to get to it (user POV)`: every way a user reaches it.
3. `Driving it with verify-sill`: starts with `Preconditions:`, then labeled bullets pairing an exact command with what you should observe.
4. `Gotchas`: traps that waste a run or make its proof wrong.

`scripts/vs.test.ts` checks this shape and that every admin route file is covered by a feature or listed under "Not mapped yet".

## Features

- [Home](home.md): dashboard cards, setup checklist, assignments, pipeline, health.
- [Entries](entries.md): post and page lists, search, filters, editing, review, publishing.
- [Comments](comments.md): moderation, filters, delete by address, settings and the entry option.
- [Media](media.md): upload, search, details, alt text.
- [Terms](terms.md): categories, tags and declared taxonomies, create, merge, the entry editor's pickers.
- [Menus](menus.md): create, add items, copy to a language, delete.
- [Users](users.md): roles, role changes, who may see the screen.
- [Account security](account-security.md): authenticator-app enrollment, recovery codes, passkeys.
- [Publishing](publishing.md): live publish state, history, republish, cache clearing, deploy hooks and CDN purging.
- [Redirects](redirects.md): redirects, the front door, the 404 log.
- [Email settings](email.md): sender, domain check, test mail.
- [Cache lifetimes](cache-settings.md): Settings → Cache.
- [Theme](theme.md): Settings → Theme, options, preview.

## Not mapped yet

These admin routes have no feature file. Add one before relying on the map for them.

- `admin/src/routes/_app/account/index.tsx` (profile and appearance)
- `admin/src/routes/_app/account/sessions.tsx` (signed-in devices)
- `admin/src/routes/_app/account/login-history.tsx` (sign-in history)
- `admin/src/routes/_app/account/sign-in.tsx` (password)
- `admin/src/routes/_app/notifications.tsx` (inbox and email preferences)
- `admin/src/routes/_app/calendar.tsx` (publishing calendar)
- `admin/src/routes/_app/releases/**` (releases list and release detail)
- `admin/src/routes/_app/integrations.tsx` (integration directory)
- `admin/src/routes/_app/integrations_.webhooks.tsx` (webhook endpoints and their delivery log)
- `admin/src/routes/_app/tools.tsx` (backups, exports and WordPress imports)
- `admin/src/routes/_app/board.tsx` (editorial board)
- `admin/src/routes/_app/security.tsx`
- `admin/src/routes/_app/settings/languages.tsx`
- `admin/src/routes/_app/settings/globals.tsx`
- `admin/src/routes/_app/settings/seo.tsx`
- `admin/src/routes/_app/settings/editorial.tsx`
- `admin/src/routes/_app/settings/publishing.tsx`
- `admin/src/routes/_app/settings/agents.tsx`
- `admin/src/routes/_app/tokens.tsx`
- `admin/src/routes/_app/translations/**`

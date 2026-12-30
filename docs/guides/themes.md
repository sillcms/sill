# Themes

A theme decides how the public site looks. Sill comes with three, all part of the site's code:

| Theme | For | Options |
| --- | --- | --- |
| `starter` | A clean blog or small site, and the reference for new themes | Accent colour, logo |
| `business` | A company site with a hero, services and contact sections, plus a blog | Accent colour, logo, opening hours |
| `twentytwentyfive` | A blog that looks like WordPress's Twenty Twenty-Five | None |

An administrator picks the theme and its options in **Settings → Theme**. Themes cannot be uploaded or
installed from the admin; [adding one](#add-options-to-a-theme) is a code change.

## Choose a theme

1. Open **Settings → Theme**. The badge **In use** marks the theme visitors see.
2. Pick a theme and set its options. The preview shows the site's own pages with them.
3. Select **Save theme**.

In server mode a save clears every cached page, and the site shows the theme within a few seconds. In
[static mode](hosting.md#static-mode) it queues a build, and the site changes when the build is live.

Each theme keeps its own options. When you switch to another theme and back, they are as you left them. A save also
stores what you changed in the other themes. If one of those values is not valid, that theme keeps its stored options, and
the page says so.

### Set on the server

The choice **Set on the server** leaves the theme to the renderer's `SITE_THEME` variable. A site that has never
chosen a theme in the admin starts there, so it looks the same after an upgrade. The card names the theme that the
variable gives when the API can reach the renderer. While the server decides, the theme has its own look:
options saved for it apply only after you choose it in the admin.

### A theme that left the code

When a deploy removes the chosen theme, visitors get `starter` with the options saved for `starter`. The API logs one
warning with `event=settings.theme_missing`, and Settings → Theme says which theme is missing. The choice stays
stored, so the theme returns if a later deploy has it again.

## Options

| Option | What it takes |
| --- | --- |
| Accent colour | A hex colour such as `#0057b8`. Empty means the theme's own colour |
| Logo | An image from the media library. It replaces the site name in the header, and the site name is its alternative text |
| Opening hours (`business`) | Up to 300 characters for the footer, with line breaks. Every language shows the same text |

An accent colour needs a contrast of at least 4.5 to 1 (WCAG AA for text) against the theme's page background, its
cards and footer, and the text on its buttons. A colour that is too light is refused with the measured contrast. You
choose the colour for light mode; dark mode uses a lighter shade of it that is readable on the dark background.

The logo is shown at most 40 pixels high and 200 pixels wide, on light and on dark backgrounds, so use an image that
is readable on both. An image used as a logo counts as used in the media library. Deleting it warns first and names
the theme; the header then goes back to the site name.

## Site icon

A theme may ship its own `<link rel="icon">` for a site that has chosen none. The icon an administrator chooses in
**Settings → Search engines** wins over it: the renderer leaves the theme's `icon`, `shortcut icon` and
`apple-touch-icon` links out and adds the site icon's PNG links, whatever order the theme wrote their attributes
in. With no site icon, the theme's links are sent unchanged.

This is central renderer behaviour, so a theme from outside the repository needs no change. The setting accepts a
square PNG of at least 512 pixels; the renderer uses the existing image pipeline for the 32-pixel browser icon and
the 180-pixel Apple touch icon, and `/favicon.ico` answers the image. Deleting the file from the media library clears
the setting.

## Preview

The preview in Settings → Theme draws the site's own published pages with the theme and options on screen, saved or
not. Its links and its search lead to other pages in the same preview; links to other sites lead there. Visitors keep
seeing the saved theme.

It works like the editor's [live preview](admin.md#live-preview). Its address is a link with a random token that opens only while
the session that made it is signed in, for up to 30 minutes. Anyone who has the link can open it until then. Each
choice you try gets an address of its own, so an open preview keeps the theme and options it was made with, also when
you go on in another tab. After many changes the oldest previews stop opening; **Draw again** makes a new one. A preview is never cached, asks search engines not to index it and leaves the analytics script out.

A static site has no previews, so there the page says so instead.

## Comments in a theme

An entry template receives the entry's approved comments as `comments` (`{data, more}`) in its props. Render them below the entry text with `web/src/components/EntryComments.astro`:

```astro
---
import EntryComments from "../../components/EntryComments.astro";
const { entry, settings, typeDef, comments } = Astro.props;
---

{comments && <EntryComments comments={comments.data} more={comments.more} lang={entry.lang} entry={entry} settings={settings} typeDef={typeDef} />}
```

The component writes the count heading, ordered list and one level of replies, keeps line breaks and marks the block so the static search index leaves it out. In server mode it also links **Leave a comment**, and **Reply** at each first comment, while the entry's type allows comments and the entry is open; a static export shows no links because the form needs the front door. The form addresses are server-owned (`/_comments/<entry id>/new`), so a theme can show or leave out these links through the component but cannot move them. `data` holds only `id`, `parent_id`, `name`, `body` and `created_at`; a theme never receives an email address or moderation state. A custom entry template that does not render `comments` shows no comments.

## Who can change it

Reading and changing the theme needs `settings:manage`, which only administrators have. The logo is a file in the
media library like any other: whoever uploaded it can still replace or delete it there, and every page changes with it. An
[API token](../reference/api.md#users-roles-and-tokens) can save the theme with the other site settings when it has that scope, but the preview
needs a browser session. See [Theme choice](../reference/api.md#theme-choice).

## Add options to a theme

A theme is a folder in `web/src/themes/`, listed in `web/src/themes/index.ts`. It exports `meta` with its key, name and
description, and optionally `options`:

```ts
import type { ThemeOption } from "../../lib/theme-options";

export const options: readonly ThemeOption[] = [
  { key: "accent", type: "color", label: "Accent colour", description: "Links and buttons." },
  { key: "logo", type: "image", label: "Logo", description: "Shown in the header instead of the site name." },
  { key: "opening_hours", type: "text", label: "Opening hours", description: "Shown in the footer.", maxLength: 300 },
];
```

- `accent` is the only colour option. It replaces the theme's accent token, and the renderer serves it in the external
  stylesheet `/theme/<theme>.<colour>.css`. A new colour has a new address, so no cache can pair a page with
  old colours.
- Draw an image named `logo` with `web/src/components/SiteLogo.astro`, whose slot holds what the header shows without one.
- Read a text with `textOption(settings, "<theme>", "<option>")` from `web/src/lib/theme-options.ts`. It returns `""` when
  nothing is set.

The API checks a save against `api/internal/themes/themes.json`, which is made from these declarations. After you add
or remove a theme, or change its `meta`, its options or its light colours, write the file again and commit it:

```sh
cd web
UPDATE_THEMES=1 bun test src/themes/catalog.test.ts
```

Without `UPDATE_THEMES`, the same test fails while the file and the themes differ. The file is built into the API, so
deploy the API and the site together.

An option that a theme no longer declares is not shown on the site.

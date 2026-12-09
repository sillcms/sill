# Business theme

A company-site theme for the CMS: a prominent home-page hero, full-width alternating content sections, a card-based blog index, and a compact article layout for other entries. On the home entry, each `h2` block starts a new visual section.

The theme expects each language to have a configured home entry and a header menu. The home hero's call to action points at the first item in that language's header menu. Hero and card images come from entries' `seo.og_image` media field; entries without one still render cleanly. A footer menu, site name, tagline and language switcher appear in the footer when configured.

## Styles

Each template imports its stylesheet from this folder: `layout.css`, `archive.css`, `singular.css` and `not-found.css`. Colors and fonts are custom properties from `tokens.ts`, served at `/theme/business.css`. Keep styles in these files; inline `<style>` and `style` attributes fail `web/test/inline.test.ts`.

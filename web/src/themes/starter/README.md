# Starter theme

The default theme, used when `SITE_THEME` is empty or unknown.

## Styles

`Layout.astro` imports `layout.css` and `archive.astro` imports `archive.css`. Colors and fonts are custom properties from `tokens.ts`, served at `/theme/starter.css`. Keep styles in these files; inline `<style>` and `style` attributes fail `web/test/inline.test.ts`.

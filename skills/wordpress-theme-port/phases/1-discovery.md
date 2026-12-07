# Phase 1: Discover and capture the source

Collect only the evidence needed for the requested page types and viewports. Create a `discovery/` directory in the port's working area with `screenshots/`, licensed reference assets when needed, and `notes.md`. Do not add downloaded theme archives or unlicensed demo assets to the repository.

## Inspect the source

Read the applicable PHP templates, `functions.php`, `theme.json`, stylesheets, scripts, and bundled notices. Record:

- template hierarchy and fallbacks;
- header, footer, content, archive, and error-page structure;
- registered post types, taxonomies, menus, sidebars, image sizes, and theme supports;
- Customizer values, blocks, shortcodes, and plugin calls;
- responsive breakpoints and interactive states;
- source and third-party licenses.

Separate theme-owned behavior from plugin-owned behavior. A visual wrapper belongs in this port; forms, synchronization, scheduled work, or WordPress admin workflows require a separate plugin-port decision.

## Capture rendered evidence

For each in-scope route, record the URL, viewport, scroll position, UI state, and a full-page screenshot. Capture desktop and mobile states when the layout changes. Inspect screenshots before relying on them: fonts and images must be loaded, cookie banners and frames must not obscure the page, and the URL must show the intended template.

Record color values, typefaces and sizes, content widths, spacing, image ratios, header and footer behavior, navigation states, focus behavior, and deliberate substitutions in `notes.md`. If a premium or authenticated source is unavailable, ask for the files; do not reconstruct hidden code from a demo.

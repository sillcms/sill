# Phase 2: Extract the design

Turn source evidence into a small implementation plan before changing templates.

## Extract tokens

Read `theme.json` and CSS custom properties first, then verify their rendered values with computed styles. Record the provenance of colors, typography, spacing, widths, radii, shadows, and breakpoints. A computed value can result from browser defaults or a media query, so keep its selector and viewport with the observation.

Map color values to the theme's `ThemeTokens` in its `web/src/themes/<key>/` folder. Put typography, layout-specific sizes and component tokens in the owning stylesheet. `web/src/lib/theme.ts` emits light and dark CSS properties, and an administrator selects the theme in Settings → Theme, or `SITE_THEME` does while none is chosen. A customizer colour, logo or short text can become one of the theme's [options](../../../docs/guides/themes.md#add-options-to-a-theme).

## Plan components and assets

List the routes, shared layout, components, component states, CMS data, and licensed assets required for the port. Prefer the theme contract in `web/src/themes/index.ts`, the Starter theme, the SEO component, URL helpers, and Portable Text renderer when their contracts fit. Record any required change rather than copying their responsibility into a second implementation.

For fonts and images, record whether the asset is user-provided, bundled under a compatible license, remotely hosted under acceptable terms, or replaced. Preserve responsive image dimensions and prevent layout shift.

End with a route-to-template table and a short list of deliberate deviations. Do not begin custom taxonomies, widgets, comments, settings, custom-type, or plugin work: those capabilities are not shipped.

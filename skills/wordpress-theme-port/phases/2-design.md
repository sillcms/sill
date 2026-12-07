# Phase 2: Extract the design

Turn source evidence into a small implementation plan before changing templates.

## Extract tokens

Read `theme.json` and CSS custom properties first, then verify their rendered values with computed styles. Record the provenance of colors, typography, spacing, widths, radii, shadows, and breakpoints. A computed value can result from browser defaults or a media query, so keep its selector and viewport with the observation.

Map palette and typography values to the token shape in `web/src/themes/themes.json` and `web/src/lib/theme.ts` only when the value belongs to a selectable site palette. Put layout-specific sizes and component tokens in the owning stylesheet. The catalog derives contrast-safe light and dark CSS properties and is selected by the `SITE_THEME` environment variable; there is no editor-managed theme setting.

## Plan components and assets

List the routes, shared layout, components, component states, CMS data, and licensed assets required for the port. Prefer the existing `Base.astro`, SEO component, URL helpers, and Portable Text renderer when their contracts fit. Record any required change rather than copying their responsibility into a second implementation.

For fonts and images, record whether the asset is user-provided, bundled under a compatible license, remotely hosted under acceptable terms, or replaced. Preserve responsive image dimensions and prevent layout shift.

End with a route-to-template table and a short list of deliberate deviations. Do not begin custom taxonomies, widgets, search, comments, settings, custom-type, or plugin work: those capabilities are not shipped.

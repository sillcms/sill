---
name: wordpress-theme-port
description: >-
  Port a WordPress theme's design and templates to this CMS's Astro public site while preserving
  evidence, behavior and licensing requirements. Do NOT use for ordinary public-site feature work
  (building-cms-site) or WordPress plugin behavior mapping (wordpress-plugin-port).
---

# Port a WordPress theme

Recreate the requested WordPress layouts and interactions in this repository's Astro site. Preserve the requested fidelity and scope; a port does not require every template or demo feature.

Load [building-cms-site](../building-cms-site/SKILL.md) for the current content, query, URL, caching, theme, and static-export contracts. Use [the concept mapping](references/concept-mapping.md) when translating WordPress responsibilities.

## Choose the evidence

Use available evidence in this order:

1. theme source, including `theme.json`, stylesheets, templates, and `functions.php`;
2. a live reference at representative desktop and mobile viewports;
3. screenshots or design files supplied by the user;
4. recorded design decisions where the source remains ambiguous.

Source code establishes behavior; a live page establishes rendered state. Record conflicts instead of silently choosing one. Do not assume demo content or assets share the theme code's license.

## Plan the port

Inventory the required page types, responsive states, components, interactions, content, and redirects. Map PHP templates to Astro routes, layouts, and components. Map only shipped WordPress concepts to existing CMS features. The current content model has fixed `post` and `page` types, categories and tags (`GET /api/public/v1/terms`) and navigation menus (`GET /api/public/v1/menus/:location/:lang`); it has no settings, widgets, search, comments, custom content types, or plugin runtime.

Use fixed Astro components for presentation that editors do not manage. Track missing editorial features in the **Content features** GitHub epic and runtime extensions in the **Plugins** epic. Do not invent an API to make the port appear complete.

## Work in phases

Read each phase when it applies:

- [Discovery and reference capture](phases/1-discovery.md)
- [Design extraction](phases/2-design.md)
- [Template conversion](phases/3-templates.md)
- [Dynamic behavior](phases/4-dynamic.md)
- [Representative content](phases/5-seed.md)
- [Rendered verification](phases/6-verify.md)

Confirm the destination before changing an existing site structure. Keep CMS reads and cache headers near the route that owns them, and keep presentational components typed and data-agnostic.

## Verify and license

Exercise every in-scope page and interaction through the Go front door. Compare matched viewports, including mobile behavior, long and missing content, right-to-left layout when relevant, empty states, and 404 output. Verify cache hit and purge behavior, then verify static export for affected routes when the task permits a build.

Inspect the source theme's license and notices. Preserve required copyright, attribution, and license text for reused code. Track fonts, icons, images, and demo content separately because their terms can differ from the theme's.

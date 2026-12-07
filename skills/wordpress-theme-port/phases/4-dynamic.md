# Phase 4: Port dynamic behavior

Separate theme presentation from application behavior. Put request-time presentation and browser interactions in Astro. Put authenticated data changes in an existing or purpose-built Go API module, and durable scheduled or asynchronous work in a River job.

## Use shipped surfaces

- Render navigation from `GET /api/v1/public/menus/:location/:lang`, one menu per theme location (`wp_nav_menu` locations map to menu `location` names), and add the `site` cache tag to every page that shows one.
- Render category and tag links from the entry's `terms` array, and add each `term:<id>` to the page's cache tags so a rename refreshes it.
- Use theme tokens from `themes.json` and deployment configuration such as `SITE_THEME`. There is no Customizer or site-settings API.
- Convert a fixed sidebar or widget to an Astro component. Editor-managed widget areas are not built.
- Convert a trusted, known shortcode's presentation during content migration or in the Portable Text renderer. There is no shortcode or custom-block extension API.

Search and comments are also absent. Track these surfaces in the **Content features** epic instead of adding placeholders that imply persistence or administration.

## Separate plugin behavior

Use [wordpress-plugin-port](../../wordpress-plugin-port/SKILL.md) for forms, external services, imports, webhooks, scheduled work, custom administration, or other behavior owned by a WordPress plugin. This CMS has no sandboxed plugin runtime yet. Implement behavior natively only when the task explicitly scopes a Go module, River job, or Astro component; otherwise record it in the **Plugins** epic.

Any native write that changes public output must record cache tags through the deploy notifier inside its transaction. Public routes must retain authorization boundaries and must not expose internal errors.

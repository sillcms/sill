# Phase 5: Prepare representative content

Use disposable CMS data to exercise the templates. The CMS has no seed-file format or schema builder, so create fixtures through the admin API, focused test helpers, or SQL used only by tests.

## Model only shipped content

Use the fixed `post` and `page` entry types with title, Portable Text body, SEO fields, language, translation group, status, and dates. Add redirects through the redirects API when the migration owns a legacy URL and its destination is known. Upload media through the media API when the design needs user-provided assets.

Menus are seeded with `PUT /api/v1/admin/menus/:location/:lang`, one call per location and language. Categories and tags are created with `POST /api/v1/admin/terms` and attached with `PUT /api/v1/admin/entries/:id/terms`. Settings, widgets, comments, search, and custom content types are not built. Use fixed Astro components only when editor control is not required. Otherwise record the gap in the **Content features** epic.

Include representative long, short, missing, translated, right-to-left, and media-rich values needed by the design. Preserve source IDs in an explicit import mapping when later reconciliation or redirects require them; the CMS entries table has no generic source-ID field.

## Handle assets and data safely

Use user-provided or clearly licensed images. Record each source and license, and match the reference aspect ratio and visual weight when substituting an asset.

Use disposable data for development and verification. Do not delete or overwrite an existing database merely to obtain clean fixtures. A fixture is not a production backup, importer, or continuing synchronization plan.

# Globals

Globals are site-wide fields such as the address, phone number, social links and footer text. An
administrator edits them once in Settings, Globals, and every page that shows one follows the edit.

## Fields and languages

Each global has a key, a label, a type and one value per language. The types are text, long text,
link, image and list of links. A language without its own value shows the default language's
value. A new site starts with `address`, `phone`, `email`, `social_links` and `footer_text`.

The key is what themes and text blocks refer to, so it cannot change once the global exists.
The label can. A global marked hidden is never shown on the public site or in the public API.

Saving a global purges every cached page, as a menu change does, so the new value shows once the
publish finishes. Globals have no drafts: a saved value is live.

## In a text block

In the entry editor, **Global value** in the toolbar inserts a global into the text. The editor
shows the value it had when inserted; the public site, the Markdown copy and previews always show
the current value. A link global shows its label as a link. When the global is deleted, or is
hidden, the page shows nothing in its place.

Before a delete, Settings, Globals lists the pages whose text or working draft inserts the global.

Inserting a global needs `entries:edit_own` or `entries:edit_any`. Changing globals needs
`settings:manage`.

## In a theme

A theme layout loads the values for the page's language with `loadGlobals(lang)` from
`web/src/lib/globals.ts` and reads them as `globals.<key>`. `globalText` and `globalLinks` return
a value of the expected shape, or an empty one. The bundled themes show the contact details, social
links and footer text through `web/src/components/GlobalsFooter.astro`.

The values come from `GET /api/public/v1/globals/:lang` (see
[the public API](../reference/public-api.md)). Every rendered page already carries the `site`
cache tag that a globals change purges, so a theme adds no tag of its own.

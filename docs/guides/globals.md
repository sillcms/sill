# Globals

Globals are site-wide fields such as the address, phone number, social links and footer text. An
administrator edits them once in Settings, Globals, and every page that shows one follows the edit.

## Fields and languages

Each global has a key, a label, a type and one value per language. The types are text, long text,
link, image and list of links. A language without its own value shows the default language's
value. A link's address can have at most 2,048 characters; a longer one saved before this limit keeps
working. A new site starts with `address`, `phone`, `email`, `social_links` and `footer_text`.

The key is what themes and text blocks refer to, so it cannot change once the global exists.
The label can. A global marked hidden is never shown on the public site or in the public API.

Saving a global purges every cached page, as a menu change does, so the new value shows once the
publish finishes. Globals have no drafts: a saved value is live.

## In a text block

In the entry editor, **Global value** in the toolbar inserts a global into the text. The picker
offers public text, long text, link and link list globals; images have no text to show in a
sentence. The inserted global is one piece the editor shows by its key: it cannot be typed into,
and formatting the text around it leaves it whole.

The entry stores only the key, stored in Portable Text as `{"_type":"global","_key":"…","key":"phone"}`
among the block's children, never the value. The public site, the Markdown copy and previews put
the current value in its place when they render the page, so the stored body, the public entries
API and search never hold a global's value. A link global shows its label as a link. When the
global is deleted, or is hidden, the page shows nothing in its place.

One entry can insert up to 1,000 globals; a save with more is refused. An entry saved before this
limit still shows its first 1,000. The values filled into one entry can take up 2 MiB together, link
addresses included. The first global whose value does not fit shows nothing, and neither do the ones
after it.

Before a delete, Settings, Globals lists the pages whose text or working draft inserts the global.
Delete stays off until that list has loaded.

Inserting a global needs `entries:edit_own` or `entries:edit_any`, and those users see only public
globals. Hidden globals and changes to any global need `settings:manage`.

## In a theme

A theme layout loads the values for the page's language with `loadGlobals(lang, Astro.locals)` from
`web/src/lib/globals.ts` and reads them as `globals.<key>`. `globalText` and `globalLinks` return
a value of the expected shape, or an empty one. Passing `Astro.locals` shares one fetch per
language between the page and its layout. The bundled themes show the contact details, social
links and footer text through `web/src/components/GlobalsFooter.astro`.

The values come from `GET /api/public/v1/globals/:lang` (see
[the public API](../reference/public-api.md)). Every rendered page already carries the `site`
cache tag that a globals change purges, so a theme adds no tag of its own.

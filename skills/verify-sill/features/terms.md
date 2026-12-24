---
id: terms
sources: [admin/src/routes/_app/terms/**, admin/src/terms.ts, admin/src/editor/Details.tsx, api/internal/terms/**, api/internal/httpapi/terms.go]
last-verified: ab200197 2026-12-24
---
# Categories, tags and declared taxonomies

Editors create, edit, merge and delete categories, tags and the terms of each taxonomy the code declares, each in one language, and see how many entries use each. In the entry editor they add, create and remove an entry's terms.

## Sub-features

- `terms-list` shows a tab per taxonomy (`Categories`, `Tags`, then each declared one by its label), a search box and a `Language` filter, with `Name`, `Slug`, `Language` and `Entries` columns.
- `terms-create` adds a category with `Name`, `Slug`, `Language`, `Parent` and `Description` (`New category`). `Language` starts as the filter's language, else the top bar's. A flat taxonomy, such as tags, has no `Parent`.
- `terms-merge` moves every entry from one term to another and deletes the first (`Merge…`).
- `terms-row-actions` offers `Edit`, `Merge…` and `Delete…` per row, and `Move … up` and `Move … down` while the list is filtered to one language.
- `terms-pickers` adds, creates and removes an entry's terms in the editor, in one row per taxonomy that covers the entry's type.

## How to get to it (user POV)

- Sidebar `Categories and tags`, or `/terms`; the `Tags` tab is `/terms?taxonomy=tag`. Once the code declares a taxonomy, the sidebar item and the heading are `Taxonomies`, and a declared one's tab is `/terms?taxonomy=<key>`.
- The pickers: open a post; its details have a row per taxonomy. On a phone, `Details: slug, date, author, terms` opens them.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline category `News` (1 entry) and tag `Release`.

- **Open.** `vs drive open /terms --as editor`. Heading `Categories and tags`, tabs `Categories` and `Tags`, row `Select News News news EN 1 Actions for News`.
- **Create.** `vs drive click --role button --name "New category"`, `vs drive fill --role textbox --name Name --value Guides`, `vs drive click --role button --name Create`, then `vs drive expect --role row --name "Select Guides Guides guides EN 0 Actions for Guides"`. The slug fills in from the name. Cross-check: `vs drive api GET /api/public/v1/terms/category/en/guides` returns 200.
- **Merge.** `vs drive click --role button --name "Actions for Guides"`, `vs drive click --role menuitem --name "Merge…"`, `vs drive select --role combobox --name "Merge into" --option News`, `vs drive click --role button --name Merge`, then `vs drive expect --role row --name "Select Guides Guides guides EN 0 Actions for Guides" --absent`. Cross-check: the public term URL above now returns 404.
- **Proof.** `vs drive snapshot --path terms/list.aria.yml` after Create and `vs drive shot --path terms/after-merge.png` after Merge.

The merge leaves two redirects (`/category/guides/` and `/category/guides/page/1/` to `/category/news/`) in the baseline until `vs down`.

With a declared taxonomy:

- **Declare it in your checkout only.** Add `api/internal/model/types/topic.go` from [Add a taxonomy](../../../docs/guides/content-types.md#add-a-taxonomy) with `Types: []string{"post"}`, return `[]model.Taxonomy{topic}` from `Taxonomies()` in `types.go`, then `vs down && vs up`. The server starts without a new lock file, so don't run `sill model lock`.
- **Open.** `vs drive open "/terms?taxonomy=topic" --as editor`. Heading `Taxonomies`, tab `Topics`, and `No topics match.`
- **Create the first term.** `vs drive click --role button --name "New topic"`, then `vs drive expect --role combobox --name Parent`: it shows only when `Language` has a value. `vs drive fill --role textbox --name Name --value Climate`, `vs drive click --role button --name Create`, then `vs drive expect --role row --name "Select Climate Climate climate EN 0 Actions for Climate"`.
- **Pick.** Get the id of `Seed draft` from `vs drive api GET "/api/v1/admin/entries?type=post&q=Seed%20draft"`, then `vs drive open /entries/<id>`, `vs drive click --role button --name "Add a topic"`, `vs drive click --role button --name Climate`, and `vs drive expect --role button --name "Remove Climate"`.
- **Create from the picker.** `vs drive click --role button --name "Add a topic"`, `vs drive fill --role textbox --name "Find or create a topic" --value Energy`, `vs drive click --role button --name "Create “Energy”"`, and `vs drive expect --role button --name "Remove Energy"`. Cross-check: `vs drive api GET /api/v1/admin/entries/<id>/terms` lists both.
- **Remove.** `vs drive click --role button --name "Remove Energy"`, then `vs drive expect --role button --name "Remove Energy" --absent`.
- **Proof.** `vs drive shot --path terms/pickers.png`, and `vs drive shot --path terms/pickers-phone.png --mobile`.
- **Undo the declaration.** `vs down`, delete `topic.go` and restore `types.go`. `git status` shows neither file. Never commit them.

## Gotchas

- Merging adds redirects from the merged term's URLs, so the Redirects tab count goes up.
- The `Language` filter matters: a term in `ar` is not listed when the filter is `en`.
- `Merge into` is a listbox, not a native select; `vs drive select` opens it and picks the option. If a listbox is already open, `select` closes it instead: press Escape first.
- `Language` in the form is a text field with suggestions. Its role is `combobox`, but `fill` sets it, not `select`.
- Opening a dialog closes messages such as `Saved “Climate”.`, so check a message before the next dialog.

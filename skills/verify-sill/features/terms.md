---
id: terms
sources: [admin/src/routes/_app/terms/**, admin/src/terms.ts, api/internal/terms/**, api/internal/httpapi/terms.go]
last-verified: 374fa0e3 2026-12-11
---
# Categories and tags

Editors create, edit, merge and delete categories and tags, each in one language, and see how many entries use each.

## Sub-features

- `terms-list` shows `Categories` and `Tags` tabs, a search box and a `Language` filter, with `Name`, `Slug`, `Language` and `Entries` columns.
- `terms-create` adds a category with `Name`, `Slug`, `Language`, `Parent` and `Description` (`New category`).
- `terms-merge` moves every entry from one term to another and deletes the first (`Merge…`).
- `terms-row-actions` offers `Edit`, `Merge…` and `Delete…` per row.

## How to get to it (user POV)

- Sidebar `Categories and tags`, or `/terms`; the `Tags` tab is `/terms?taxonomy=tag`.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline category `News` (1 entry) and tag `Release`.

- **Open.** `vs drive open /terms --as editor`. Heading `Categories and tags`, row `News news EN 1 Actions for News`.
- **Create.** `vs drive click --role button --name "New category"`, `vs drive fill --role textbox --name Name --value Guides`, `vs drive click --role button --name Create`, then `vs drive expect --role row --name "Guides guides EN 0 Actions for Guides"`. The slug fills in from the name. Cross-check: `vs drive api GET /api/public/v1/terms/category/en/guides` returns 200.
- **Merge.** `vs drive click --role button --name "Actions for Guides"`, `vs drive click --role menuitem --name "Merge…"`, `vs drive select --role combobox --name "Merge into" --option News`, `vs drive click --role button --name Merge`, then `vs drive expect --role row --name "Guides guides EN 0 Actions for Guides" --absent`. Cross-check: the public term URL above now returns 404.
- **Proof.** `vs drive snapshot --path terms/list.aria.yml` after Create and `vs drive shot --path terms/after-merge.png` after Merge.

The merge leaves two redirects (`/category/guides/` and `/category/guides/page/1/` to `/category/news/`) in the baseline until `vs down`.

## Gotchas

- Merging adds redirects from the merged term's URLs, so the Redirects tab count goes up.
- The `Language` filter matters: a term in `ar` is not listed when the filter is `en`.
- `Merge into` is a listbox, not a native select; `vs drive select` opens it and picks the option. If a listbox is already open, `select` closes it instead: press Escape first.

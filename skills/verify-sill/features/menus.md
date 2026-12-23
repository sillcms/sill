---
id: menus
sources: [admin/src/routes/_app/menus/**, admin/src/menus.ts, api/internal/menus/**, api/internal/httpapi/menus.go]
last-verified: fb0f0921 2026-12-23
---
# Menus

Editors build navigation menus for a theme location in one language, add pages, links and headings as items, copy a menu to another language and delete it.

## Sub-features

- `menus-list` lists menus with `Name`, `Location`, `Language` and `Updated`.
- `menus-create` makes an empty menu from `New menu` with `Name`, `Location` and `Language`, and opens its editor.
- `menus-items` adds a page or post from `Add items`, then `Save menu`.
- `menus-copy` copies a menu to another language (`Copy to language…`), pointing entry items at translations where they exist.
- `menus-delete` deletes a menu and its items after confirmation (`Delete…`).

## How to get to it (user POV)

- Sidebar `Menus`, or `/menus`; a row's name link or `Edit` opens `/menus/<id>`.
- `All menus` on the editor returns to the list.

## Driving it with verify-sill

Preconditions:

- `vs doctor` passes. Baseline menu `Main` at `main` in `en`; languages `en` and `ar`.

- **Open.** `vs drive open /menus --as editor`. Heading `Menus`, row `Main main EN … Actions for Main (en)`.
- **Create.** `vs drive click --role button --name "New menu"`, `vs drive fill --role textbox --name Name --value Footer`, `vs drive fill --role textbox --name Location --value footer`, `vs drive click --role button --name Create`. The editor opens with heading `Menu: footer` and `No items yet.`
- **Add an item.** `vs drive fill --role searchbox --name "Add a page or post (en)" --value about`, `vs drive press --key Enter`, `vs drive click --role button --name Add`, `vs drive click --role button --name "Save menu"`. The `Items` list has `Label` `About`, and `Saved at <time>.` shows. Cross-check: `vs drive api GET /api/public/v1/menus/footer/en` lists one item with `"href":"/about/"`.
- **Copy to Arabic.** `vs drive open /menus`, `vs drive click --role button --name "Actions for Footer (en)"`, `vs drive click --role menuitem --name "Copy to language…"`, `vs drive fill --role combobox --name Language --value ar`, `vs drive click --role button --name Copy`. The Arabic menu's editor opens. Cross-check: `vs drive api GET /api/public/v1/menus/footer/ar` has the same item.
- **Delete (restores the baseline).** `vs drive open /menus`, `vs drive click --role button --name "Actions for Footer (ar)"`, `vs drive click --role menuitem --name "Delete…"`, `vs drive click --role button --name Delete`; repeat with `"Actions for Footer (en)"`. Then `vs drive expect --role button --name "Actions for Footer (ar)" --absent` and `vs drive expect --role button --name "Actions for Footer (en)" --absent`.
- **Proof.** `vs drive snapshot --path menus/editor.aria.yml` after Add an item; `vs drive shot --path menus/list.png` after Copy.

## Gotchas

- The copy dialog's `Language` is a text box with suggestions, so use `fill`, not `select`.
- A menu's action button names its language (`Actions for Footer (ar)`), because each language has its own copy of the menu under the same name.
- Never delete `Main`: the other recipes and the theme use it.

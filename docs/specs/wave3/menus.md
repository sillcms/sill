# menus: navigation menus (migration 00007)

- Migration `00007_menus.sql`: `menus` (id uuid pk, location text, lang text references languages(code), name text,
  timestamps, unique (location, lang)) and `menu_items` (id uuid pk, menu_id references menus on delete cascade,
  parent_id uuid null references menu_items on delete cascade, position int, label text, entry_id uuid null references
  entries on delete cascade, url text null, new_tab boolean default false, check that exactly one of entry_id and url
  is set). `url` follows the same rule as a redirect target (site path or absolute http(s) URL).
- New package `api/internal/menus`. Location is a short slug such as `header` or `footer`.
- Capability `CapMenusManage` for editor and administrator.
- Admin routes: `GET /menus`, `GET /menus/:id`, `PUT /menus/:location/:lang` (creates or replaces the whole menu:
  name plus a nested `items` tree, at most 3 levels and 200 items, written in one transaction), `DELETE /menus/:id`.
- Public route: `GET /menus/:location/:lang` returns the tree with an `href` for each item. For entry items compute the
  path with `redirects.EntryPath` and the active languages; drop items (and their children) whose entry is not
  published. An unknown menu returns an empty tree with 200, not 404.
- Cache tags: every menu write tags `site` (navigation is on every page).
- Also: when an entry that appears in a menu is published, unpublished, or changes slug, the menu output changes. In
  `content.tagsForChange` that case already yields `site` when navigation changes; check whether it covers menu
  membership and, if not, add the smallest fix (a query for "is this entry in any menu") with a test.
- Tests as in the shared rules, plus: depth and size limits, both `entry_id` and `url` set is rejected, unpublished
  entries are hidden publicly, replacing a menu removes old items.

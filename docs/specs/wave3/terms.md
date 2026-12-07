# terms: categories and tags (migration 00006)

- Migration `00006_terms.sql`: `terms` (id uuid pk, taxonomy text check in ('category','tag'), lang text references
  languages(code), slug, name, description text default '', translation_group uuid, parent_id uuid null references
  terms on delete set null, timestamps, unique (taxonomy, lang, slug)) and `entry_terms` (entry_id references entries
  on delete cascade, term_id references terms on delete cascade, primary key of both).
- New package `api/internal/terms` with a store. Slug rules match entries (reuse the same pattern).
- Capability `CapTermsManage` for editor and administrator.
- Admin routes: `GET/POST /terms`, `PUT/DELETE /terms/:id` (need `CapTermsManage`);
  `GET /entries/:id/terms` and `PUT /entries/:id/terms` with body `{"term_ids": [...]}` replacing the set. The PUT uses
  the same permission check as editing that entry, and rejects terms whose `lang` differs from the entry's.
- Public routes: `GET /terms?taxonomy=&lang=` (with a `count` of published entries per term),
  `GET /terms/:taxonomy/:lang/:slug` and `GET /terms/:taxonomy/:lang/:slug/entries` (published entries, newest first).
  Also add `terms` (id, taxonomy, slug, name) to the public single-entry response as a sibling of `translations`.
- Cache tags: add `term:<id>` for every term whose page list changed. Changing an entry's terms while it is published
  tags `entry:<id>` and each added or removed `term:<id>`. Renaming or deleting a term tags `term:<id>` and
  `list:post:<lang>`. Document the new tag in the ADR tag list.
- Tests as in the shared rules, plus: language mismatch rejected, deleting a term removes its links, counts only
  include published entries.

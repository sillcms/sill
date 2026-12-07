# revisions: entry history (migration 00008)

- Migration `00008_entry_revisions.sql`: `entry_revisions` (id uuid pk, entry_id references entries on delete cascade,
  title, slug, status, body jsonb, seo jsonb, author_id uuid null references users on delete set null,
  created_at timestamptz default now()), index on (entry_id, created_at desc).
- Put the logic in a new file `api/internal/content/revisions.go`. In `Store.Update` add one call that, inside the same
  transaction and before the update is applied, saves the entry's current state as a revision, but only when title,
  slug, body or seo actually change. Keep the newest 50 revisions per entry (delete older ones in the same transaction).
  `author_id` is the user making the change: pass it through (`Update` gains an `editor *auth.User` argument; update
  the callers and tests).
- Admin routes in a new file `api/internal/httpapi/revisions.go`:
  `GET /entries/:id/revisions` (newest first, without bodies), `GET /entries/:id/revisions/:rev` (full),
  `POST /entries/:id/revisions/:rev/restore`. Restore goes through the normal update path, so it creates a new revision
  of the state it replaces and produces the normal cache tags. Read access follows `auth.CanAccessEntry`; restore
  follows `auth.CanEditEntry`.
- Tests: an update creates one revision with the old values; a no-op update creates none; the 50 limit holds; restore
  brings the old title and body back and tags the entry when it is published; a contributor cannot read another
  author's revisions.

# sched: scheduled publishing (migration 00005)

The `entries.status` check already allows `scheduled`, but nothing publishes such entries.

- Migration `00005_scheduled_publishing.sql`: add `publish_at timestamptz` to `entries`, a partial index on
  `publish_at WHERE status = 'scheduled'`, and a check that `status = 'scheduled'` implies `publish_at IS NOT NULL`.
- `content.Entry` and `content.Input` get `publish_at` (optional RFC 3339). Setting status `scheduled` without a
  `publish_at` is a validation error. A scheduled entry is not public (it must not appear in the public endpoints).
- New package `api/internal/scheduler`: a River periodic job (every minute, queue `deploy` or its own queue with one
  worker, unique so two API instances do not both run it) that, in one transaction, selects due entries
  (`status = 'scheduled' AND publish_at <= now()`, `FOR UPDATE SKIP LOCKED`), sets `status = 'published'`,
  `published_at = publish_at`, and calls the notifier once with the union of the same tags a manual publish produces
  (reuse `content` logic; export a small helper rather than copying it).
- Permissions: scheduling needs the same capability as publishing.
- Tests: a due entry becomes published and its tags land in `pending_publish_tags`; a future entry is untouched;
  scheduled entries are absent from `ListPublished`/`GetPublished`; running the job twice is harmless.

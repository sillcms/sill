-- +goose Up
-- A redirect an entry's move wrote starts or ends at an address of the entry's
-- language. One that does neither, of an entry whose language is switched off,
-- sends visitors of the default language's address somewhere the entry is not.
-- Redirects an editor changed, and those of deleted entries, have no entry_id
-- and stay, as do those of a language that has been switched on again.
DELETE FROM redirects r
USING entries e JOIN languages l ON l.code = e.lang
WHERE e.id = r.entry_id
  AND NOT l.active AND NOT l.is_default AND l.url_prefix <> ''
  AND NOT starts_with(r.source_path, '/' || l.url_prefix || '/')
  AND NOT starts_with(r.target, '/' || l.url_prefix || '/');

-- +goose Down
-- The removed redirects can't be restored.
SELECT 1;

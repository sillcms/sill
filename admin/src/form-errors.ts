import type { FieldValues, Path, UseFormSetError } from 'react-hook-form';
import { ApiError } from './api';

// Puts every errors[] entry of a Problem response on its form field and
// focuses the first invalid field in form order. `fields` is the allow-list
// of form fields in visual order: the server's field names are not trusted to
// be form paths. Anything that does not land on a field goes to root.server.
// Returns true when at least one field error was set.
export function applyServerErrors<T extends FieldValues>(
  error: unknown,
  setError: UseFormSetError<T>,
  fields: readonly Path<T>[],
): boolean {
  if (!(error instanceof ApiError)) {
    setError('root.server', { message: 'Could not reach the server.' });
    return false;
  }
  const messages = new Map<Path<T>, string>();
  let unplaced = 0;
  for (const { field, message } of error.errors) {
    const name = fields.find((f) => f === field);
    if (!name) unplaced++;
    else messages.set(name, messages.has(name) ? `${messages.get(name)} ${message}` : message);
  }
  let focused = false;
  for (const name of fields) {
    const message = messages.get(name);
    if (message === undefined) continue;
    setError(name, { type: 'server', message }, { shouldFocus: !focused });
    focused = true;
  }
  if (unplaced > 0 || !focused) {
    setError('root.server', { type: 'server', message: error.message });
  }
  return focused;
}

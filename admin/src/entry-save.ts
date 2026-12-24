import { api, ApiError, type Profile } from './api';
import type { Entry, EntryInput } from './entries';

// The entry version contract (#22): every entry response carries `version`,
// PUT sends it back as If-Match, and ?autosave=1 saves without a revision.
// An entry without `version` comes from an API that predates #22; it is saved
// the old way, with neither the header nor the parameter.

export class StaleVersionError extends Error {
  readonly currentVersion: number | undefined;

  constructor(currentVersion: number | undefined) {
    super('This entry was changed elsewhere after you opened it.');
    this.currentVersion = currentVersion;
  }
}

// The API's limit on an entry body (MaxBodyBytes in api/internal/content).
export const MAX_BODY_BYTES = 2 * 1024 * 1024;

// The API closes the connection on a request far over the limit, which a
// browser reports as a network failure, so the editor is told before sending.
function checkBodySize(body: EntryInput['body']) {
  if (new TextEncoder().encode(JSON.stringify(body ?? [])).length <= MAX_BODY_BYTES) return;
  const message = 'This entry is too large to save: its content may be at most 2 MiB. Split it into several entries.';
  throw new ApiError(422, message, 'body', [{ field: 'body', message }]);
}

export const SAVE_REFUSED =
  "You don't have permission to change this entry. A scheduled entry can be changed only by someone who can publish it.";

// A refused write says only "forbidden"; this puts it in words an editor can
// act on. Every other error passes through.
export function explainRefusal(err: unknown): unknown {
  if (!(err instanceof ApiError) || err.status !== 403 || err.message !== 'forbidden') return err;
  return new ApiError(err.status, SAVE_REFUSED, err.field, err.errors, err.problem, err.retryAfter);
}

// Whose typing a page holds, as X-CMS-User sends it: the user, and the
// administrator when one is viewing as that user. The server refuses a save
// whose session belongs to anyone else, because another tab can change the
// session under an open editor.
export function typistOf(me: Pick<Profile, 'id' | 'impersonation'>): string {
  return me.impersonation ? `${me.id}/${me.impersonation.administrator_id}` : me.id;
}

export type SaveOptions = { version: number | undefined; autosave: boolean; typist: string | undefined };

export function supportsVersions(entry: Entry): boolean {
  return typeof entry.version === 'number';
}

export async function saveEntry(id: string, input: EntryInput, { version, autosave, typist }: SaveOptions): Promise<Entry> {
  checkBodySize(input.body);
  const versioned = typeof version === 'number';
  const path = versioned && autosave ? `/entries/${id}?autosave=1` : `/entries/${id}`;
  try {
    const { data } = await api<{ data: Entry }>(path, {
      method: 'PUT',
      body: JSON.stringify(input),
      headers: { ...(versioned && { 'If-Match': `"${version}"` }), ...(typist && { 'X-CMS-User': typist }) },
    });
    return data;
  } catch (err) {
    if (versioned && err instanceof ApiError && err.status === 409 && err.problem.code === 'stale_version') {
      const current = err.problem.current_version;
      throw new StaleVersionError(typeof current === 'number' ? current : undefined);
    }
    throw explainRefusal(err);
  }
}

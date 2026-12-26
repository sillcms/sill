import { formatDateTime } from './format';

export function EmailChange({ at, name }: { at: string; name: string | null }) {
  if (Date.parse(at) === 0) return null;
  const when = <time dateTime={at}>{formatDateTime(at)}</time>;
  // Without a name the account was deleted or the change is older than this record.
  if (name === null) return <p className="pg-note">Last changed {when}</p>;
  return <p className="pg-note">Last changed by <bdi>{name}</bdi>, {when}</p>;
}

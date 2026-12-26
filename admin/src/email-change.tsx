import { formatDateTime } from './format';

export function EmailChange({ at, name }: { at: string; name: string | null }) {
  if (Date.parse(at) === 0) return null;
  return <p className="pg-note">Last changed by <bdi>{name ?? 'a deleted user'}</bdi>, <time dateTime={at}>{formatDateTime(at)}</time></p>;
}

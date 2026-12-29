export function linkOriginMismatch(link: string, currentOrigin: string): { linkOrigin: string; currentOrigin: string } | null {
  const linkOrigin = new URL(link).origin;
  return linkOrigin === currentOrigin ? null : { linkOrigin, currentOrigin };
}

export function AdminLinkWarning({ link }: { link: string }) {
  const mismatch = linkOriginMismatch(link, window.location.origin);
  if (!mismatch) return null;
  return (
    <p className="pg-alert" role="alert">
      This link opens <bdi>{mismatch.linkOrigin}</bdi>, but you are using <bdi>{mismatch.currentOrigin}</bdi>. If people can't open it, set{' '}
      <code>ADMIN_URL</code> on the server and make a new link.
    </p>
  );
}

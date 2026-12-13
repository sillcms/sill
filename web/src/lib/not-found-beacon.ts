// The front door logs the 404s it serves itself, so only a static export bound
// for another host reports them from the browser. The CMS's own static builds
// never receive NOT_FOUND_BEACON_URL.
export function notFoundBeaconURL(staticOutput: boolean, configured: string | undefined): string | undefined {
  if (!staticOutput || !configured) return undefined;
  let url: URL;
  try {
    url = new URL(configured);
  } catch {
    return undefined;
  }
  return url.protocol === "https:" || url.protocol === "http:" ? url.href : undefined;
}

export function beaconBody(path: string, referrer: string): string {
  return JSON.stringify({ path, referrer });
}

export function sendNotFoundBeacon() {
  const meta = document.querySelector("meta[data-not-found-beacon]");
  if (!(meta instanceof HTMLMetaElement) || !meta.content) return;
  // A string body goes out as text/plain, which needs no CORS preflight.
  navigator.sendBeacon(meta.content, beaconBody(location.pathname, document.referrer));
}

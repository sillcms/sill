// The not-found log keeps only the referrer's origin and path, and the front
// door refuses a beacon over 1 KiB, so a long referrer is cut to the 500
// characters the log stores.
export function beaconReferrer(referrer: string): string {
  try {
    const url = new URL(referrer);
    return (url.origin + url.pathname).slice(0, 500);
  } catch {
    return "";
  }
}

export function beaconBody(path: string, referrer: string): string {
  return JSON.stringify({ path, referrer: beaconReferrer(referrer) });
}

export function sendNotFoundBeacon() {
  const meta = document.querySelector("meta[data-not-found-beacon]");
  if (!(meta instanceof HTMLMetaElement) || !meta.content) return;
  // A string body goes out as text/plain, which needs no CORS preflight.
  navigator.sendBeacon(meta.content, beaconBody(location.pathname, document.referrer));
}

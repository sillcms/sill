// Astro only resizes absolute remote images, and the renderer cannot read the
// site's own relative /media/ paths, so they are resolved against the media
// origin fixed at build time (CMS_MEDIA_URL), the only host Astro may resize from.
declare const __CMS_MEDIA_ORIGIN__: string | undefined;
// With MEDIA_PUBLIC_URL set, the front door redirects /media/ to this origin.
declare const __CMS_MEDIA_PUBLIC_ORIGIN__: string | undefined;

export const mediaOrigin: string =
  typeof __CMS_MEDIA_ORIGIN__ === "string" ? __CMS_MEDIA_ORIGIN__ : "http://localhost:4321";
export const mediaPublicOrigin: string =
  typeof __CMS_MEDIA_PUBLIC_ORIGIN__ === "string" ? __CMS_MEDIA_PUBLIC_ORIGIN__ : "";

// Returns "" for anything Astro cannot render as an image: only http(s) URLs
// and site paths work. The API marks CMS media with a /media/ path but uses its
// own site origin, so absolute /media/ URLs are read from the media origin too;
// an author can already use the same path relatively.
export function mediaSrc(src: string, origin: string, siteOrigin = ""): string {
  // Browsers and URL parsers read "/\host" as "//host", so a backslash or
  // control character would turn a site path into a remote one.
  if (/[\\\u0000-\u001f\u007f]/.test(src)) return "";
  if (src.startsWith("/media/")) return new URL(src, origin).href;
  if (src.startsWith("/") && !src.startsWith("//")) return src;
  let url: URL;
  try {
    url = new URL(src);
  } catch {
    return "";
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return "";
  if (siteOrigin && url.pathname.startsWith("/media/")) {
    return new URL(url.pathname + url.search, origin).href;
  }
  return url.href;
}

// The hero comes from author-supplied seo.og_image, so like body images it is
// only taken from the media origin's /media/, the public media origin or a site
// path, never fetched from an arbitrary host during a static build.
export function heroImageSrc(src: string, origin: string, siteOrigin = "", publicOrigin = mediaPublicOrigin): string {
  const resolved = mediaSrc(src, origin, siteOrigin);
  if (resolved.startsWith("/")) return resolved;
  try {
    const url = new URL(resolved);
    if (publicOrigin && url.origin === new URL(publicOrigin).origin) return resolved;
    return url.origin === new URL(origin).origin && url.pathname.startsWith("/media/") ? resolved : "";
  } catch {
    return "";
  }
}

// A static build downloads every image; one missing file would fail the whole
// build, so such an image is left out and logged instead. Redirects are only
// followed once and only to the public media origin, so a build never probes
// an internal host.
export async function mediaAvailable(src: string, fetcher: typeof fetch = fetch, publicOrigin = mediaPublicOrigin): Promise<boolean> {
  if (!/^https?:/.test(src)) return true;
  try {
    const init: RequestInit = { method: "HEAD", redirect: "manual", signal: AbortSignal.timeout(5000) };
    let response = await fetcher(src, init);
    const location = response.headers.get("location");
    if (publicOrigin && response.status >= 300 && response.status < 400 && location) {
      const target = new URL(location, src);
      if (target.origin === new URL(publicOrigin).origin) response = await fetcher(target.href, init);
    }
    const isImage = (response.headers.get("content-type") ?? "").startsWith("image/");
    if (!response.ok || !isImage) console.warn(`[cms] not an available image, left out of the build: ${src}`);
    return response.ok && isImage;
  } catch {
    console.warn(`[cms] image unreachable, left out of the build: ${src}`);
    return false;
  }
}

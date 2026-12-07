// Astro only resizes absolute remote images, and the renderer cannot read the
// site's own relative /media/ paths, so they are resolved against the media
// origin fixed at build time (CMS_MEDIA_URL), the only host Astro may resize from.
declare const __CMS_MEDIA_ORIGIN__: string | undefined;

export const mediaOrigin: string =
  typeof __CMS_MEDIA_ORIGIN__ === "string" ? __CMS_MEDIA_ORIGIN__ : "http://localhost:4321";

// Returns "" for anything Astro cannot render as an image: only http(s) URLs
// and site paths work. The site's own public /media/ URLs are read from the
// media origin too, so they are resized like relative ones.
export function mediaSrc(src: string, origin: string, siteOrigin = ""): string {
  if (src.startsWith("/media/")) return new URL(src, origin).href;
  if (src.startsWith("/") && !src.startsWith("//")) return src;
  let url: URL;
  try {
    url = new URL(src);
  } catch {
    return "";
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return "";
  if (siteOrigin && url.origin === siteOrigin && url.pathname.startsWith("/media/")) {
    return new URL(url.pathname + url.search, origin).href;
  }
  return url.href;
}

// A static build downloads every image; one missing file would fail the whole
// build, so such an image is left out and logged instead.
export async function mediaAvailable(src: string, fetcher: typeof fetch = fetch): Promise<boolean> {
  if (!/^https?:/.test(src)) return true;
  try {
    const response = await fetcher(src, { method: "HEAD" });
    const isImage = (response.headers.get("content-type") ?? "").startsWith("image/");
    if (!response.ok || !isImage) console.warn(`[cms] not an available image, left out of the build: ${src}`);
    return response.ok && isImage;
  } catch {
    console.warn(`[cms] image unreachable, left out of the build: ${src}`);
    return false;
  }
}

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
// MEDIA_PUBLIC_URL with MEDIA_S3_PREFIX, ending in "/": a storage key appended
// to it is that object's public URL, as the API builds it.
declare const __CMS_MEDIA_PUBLIC_BASE__: string | undefined;
export const mediaPublicBase: string =
  typeof __CMS_MEDIA_PUBLIC_BASE__ === "string" ? __CMS_MEDIA_PUBLIC_BASE__ : "";
// The public site, API and renderer origins, for recognizing media addresses a
// static export must not keep pointing at any of these services.
declare const __SILL_SITE_ORIGIN__: string | undefined;
declare const __CMS_API_ORIGIN__: string | undefined;
declare const __CMS_RENDERER_ORIGIN__: string | undefined;
const siteOrigin = typeof __SILL_SITE_ORIGIN__ === "string" ? __SILL_SITE_ORIGIN__ : "";
const apiOrigin = typeof __CMS_API_ORIGIN__ === "string" ? __CMS_API_ORIGIN__ : "http://localhost:8795";
const rendererOrigin = typeof __CMS_RENDERER_ORIGIN__ === "string" ? __CMS_RENDERER_ORIGIN__ : "";

export type MediaOutputOptions = {
  mediaCopied?: boolean;
  publicBase?: string;
  origins?: string[];
};

function mediaOutputOptions(options: MediaOutputOptions): Required<MediaOutputOptions> {
  return {
    mediaCopied: options.mediaCopied ?? process.env.STATIC_MEDIA_COPIED === "1",
    publicBase: options.publicBase ?? mediaPublicBase,
    origins: options.origins ?? [mediaOrigin, siteOrigin, apiOrigin, rendererOrigin].filter(Boolean),
  };
}

function rootMediaHref(href: string, origins: string[]): string {
  if (href.startsWith("/media/")) return href;
  let url: URL;
  try {
    url = new URL(href);
  } catch {
    return href;
  }
  if ((url.protocol !== "http:" && url.protocol !== "https:") || !url.pathname.startsWith("/media/") || !origins.includes(url.origin)) return href;
  return url.pathname + url.search + url.hash;
}

// Sill's static publisher copies the uploads a build uses into the export and
// says so with STATIC_MEDIA_COPIED. Only then can an upload addressed through
// the API, renderer or site origin be served from the export itself.
export function mediaOutputHref(href: string, options: MediaOutputOptions = {}): string {
  const resolved = mediaOutputOptions(options);
  if (!resolved.mediaCopied || resolved.publicBase) return href;
  return rootMediaHref(href, resolved.origins);
}

// Metadata formats that require an absolute address use SITE_URL for the same
// upload, so they never name the API or renderer in a static export.
export function absoluteMediaHref(href: string, site: string | URL, options: MediaOutputOptions = {}): string {
  const resolved = mediaOutputOptions(options);
  if (!resolved.mediaCopied || resolved.publicBase) return href;
  const root = rootMediaHref(href, resolved.origins);
  return root.startsWith("/") ? new URL(root, site).href : href;
}

// The only widths the front door lets the image endpoint make, so each image
// has a fixed set of copies.
export const imageWidths = [640, 750, 828, 960, 1080, 1280, 1600, 1920];
// The site icon's two fixed copies; png because apple-touch-icon does not take WebP.
export const iconWidths = [32, 180];
export const imageQuality = 85;

export type ImageBox = { width: number; height: number };

// The point an editor marked to keep in view when an image is cropped, from 0
// to 1 across and down; the API leaves both out for the centre.
export type Focal = { focal_x?: number | null | undefined; focal_y?: number | null | undefined };

// The focal point as two classes on a 5% grid, which cms-image.css turns into
// object-position: the site ships no style attributes, so the position cannot
// be written on the element. Undefined for the centre, which is the default.
export function focalClass(focal?: Focal | null): string | undefined {
  const x = focal?.focal_x;
  const y = focal?.focal_y;
  if (typeof x !== "number" || typeof y !== "number" || !Number.isFinite(x) || !Number.isFinite(y)) return undefined;
  const step = (v: number) => Math.round(Math.min(1, Math.max(0, v)) * 20) * 5;
  const [px, py] = [step(x), step(y)];
  return px === 50 && py === 50 ? undefined : `cms-focal-x-${px} cms-focal-y-${py}`;
}
// width and height are the size the image is shown at; src is the fallback copy.
export type ResponsiveImage = ImageBox & { src: ImageBox; widths: number[]; sizes: string };

// The size of an image whose dimensions may be missing, such as a cover.
export function knownBox(image?: { width?: number; height?: number } | null): ImageBox | undefined {
  return image?.width && image.height ? { width: image.width, height: image.height } : undefined;
}

// Image props for a picture shown at most display.width CSS pixels wide: the
// listed widths up to twice that, stopping at the first one that holds the
// whole original, and a fallback at the first listed width that covers the
// display. The element keeps the display size, which the themes' CSS stretches
// it to anyway, so a copy is only ever larger than its box. Heights keep the
// original's shape.
export function responsiveImage(display: ImageBox, original?: ImageBox): ResponsiveImage {
  const shape = original ?? display;
  const shown = display.width;
  const candidates = imageWidths.filter((width) => width <= display.width * 2);
  const listed = candidates.length ? candidates : imageWidths.slice(0, 1);
  const whole = original ? listed.findIndex((width) => width >= original.width) : -1;
  const widths = whole === -1 ? listed : listed.slice(0, whole + 1);
  const fallback = widths.find((width) => width >= shown) ?? widths.at(-1) ?? shown;
  const height = (width: number) => Math.round((width * shape.height) / shape.width);
  return {
    width: shown,
    height: height(shown),
    src: { width: fallback, height: height(fallback) },
    widths,
    sizes: `(min-width: ${shown}px) ${shown}px, 100vw`,
  };
}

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

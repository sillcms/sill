import type { LocalImageService } from "astro";
import sharp from "astro/assets/services/sharp";
import { iconWidths, imageQuality, imageWidths, mediaOrigin, mediaPublicBase } from "./media";

// mediaHref accepts an uploaded file the way the front door's imageHref does:
// a /media/ path or a URL under the public media base, written plainly (no
// percent-encoding, backslashes, empty or dot segments), and never a pending
// upload, whose bytes can still be rewritten through its signed URL. Any
// "pending" segment is refused, so a base built without MEDIA_S3_PREFIX still
// refuses pending keys under the prefix.
export function mediaHref(href: string, publicBase: string): boolean {
  if (/[%\\\0?#]/.test(href)) return false;
  let rest: string;
  if (href.startsWith("/media/")) {
    rest = href.slice("/media/".length);
  } else if (publicBase !== "" && publicBase.endsWith("/") && href.startsWith(publicBase)) {
    rest = href.slice(publicBase.length);
  } else {
    return false;
  }
  const segments = rest.split("/");
  return segments.every((s) => s !== "" && s !== "." && s !== ".." && s.toLowerCase() !== "pending");
}

// The first 8 hex characters of the file's sha256. It only makes a replaced
// file's copies new URLs; the front door ignores its value.
const versionPattern = /^[0-9a-f]{8}$/;

// The transforms the site's images use, as the front door checks them. The
// endpoint applies the same rule itself, whatever path reached it.
export function allowedTransform(params: URLSearchParams, publicBase = mediaPublicBase): boolean {
  const names = [...params.keys()];
  const version = params.get("v");
  const expected = version === null ? 4 : 5;
  if (names.length !== expected || new Set(names).size !== expected) return false;
  if (version !== null && !versionPattern.test(version)) return false;
  const width = params.get("w") ?? "";
  const format = params.get("f");
  const image = format === "webp" && imageWidths.map(String).includes(width);
  const icon = format === "png" && iconWidths.map(String).includes(width);
  return mediaHref(params.get("href") ?? "", publicBase) && (image || icon) && params.get("q") === String(imageQuality);
}

// Astro's sharp service with the /_image URL the front door expects: no height
// (the copy keeps the original's shape) and an uploaded file named by its
// /media/ path alone. The renderer reads that path from its own media origin,
// so the front door never needs to know which address that is.
const service: LocalImageService = {
  ...sharp,
  getURL(options, imageConfig, request) {
    const { height: _height, ...rest } = options;
    const url = sharp.getURL(rest, imageConfig, request);
    if (typeof url !== "string" || typeof options.src !== "string" || !options.src.startsWith(`${mediaOrigin}/media/`)) return url;
    const [path = "", query = ""] = url.split("?", 2);
    const params = new URLSearchParams(query);
    params.set("href", options.src.slice(mediaOrigin.length));
    if (typeof options.version === "string" && versionPattern.test(options.version)) params.set("v", options.version);
    return `${path}?${params}`;
  },
  // version only changes the URL; it is not an attribute of the <img>.
  getHTMLAttributes(options, imageConfig, logger) {
    const { version: _version, ...rest } = options;
    return sharp.getHTMLAttributes?.(rest, imageConfig, logger) ?? {};
  },
  // A static export names the file from these, so a replaced file of the same
  // size gets a new name.
  propertiesToHash: ["src", "width", "height", "format", "quality", "fit", "position", "background", "version"],
  parseURL(url, imageConfig, logger) {
    if (!allowedTransform(url.searchParams)) return undefined;
    const href = url.searchParams.get("href") ?? "";
    if (!href.startsWith("/media/")) return sharp.parseURL(url, imageConfig, logger);
    const absolute = new URL(url);
    absolute.searchParams.set("href", mediaOrigin + href);
    return sharp.parseURL(absolute, imageConfig, logger);
  },
};

export default service;

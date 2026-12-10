import type { LocalImageService } from "astro";
import sharp from "astro/assets/services/sharp";
import { mediaOrigin } from "./media";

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
    return `${path}?${params}`;
  },
  parseURL(url, imageConfig, logger) {
    const href = url.searchParams.get("href");
    if (href?.startsWith("/media/")) {
      const absolute = new URL(url);
      absolute.searchParams.set("href", mediaOrigin + href);
      return sharp.parseURL(absolute, imageConfig, logger);
    }
    return sharp.parseURL(url, imageConfig, logger);
  },
};

export default service;

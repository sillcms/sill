import type { LocalImageService } from "astro";
import sharp from "astro/assets/services/sharp";

// Astro's sharp service, except that /_image URLs carry no height: the front
// door accepts only href, width, format and quality, and the copy keeps the
// original's shape.
const service: LocalImageService = {
  ...sharp,
  getURL(options, imageConfig, request) {
    const { height: _height, ...rest } = options;
    return sharp.getURL(rest, imageConfig, request);
  },
};

export default service;

import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { siteSettings } from "./cms";
import { mediaOrigin, mediaSrc } from "./media";

// A static host has no front door for the browser's fixed icon address, so the
// build writes the chosen PNG under it. The file stays PNG bytes: every current
// browser accepts them at this address, and _headers names their true type.
export async function writeStaticFavicon(dir: string, origin = mediaOrigin, fetcher: typeof fetch = fetch): Promise<void> {
  const icon = (await siteSettings()).site_icon;
  if (!icon) return;
  const src = mediaSrc(icon.url, origin);
  if (!src) throw new Error("static favicon: the site icon is not a media file");
  const response = await fetcher(src, { signal: AbortSignal.timeout(5000) });
  if (!response.ok || response.headers.get("content-type") !== "image/png") {
    throw new Error(`static favicon: the site icon is not available as a PNG: ${response.status}`);
  }
  await writeFile(join(dir, "favicon.ico"), new Uint8Array(await response.arrayBuffer()));
}

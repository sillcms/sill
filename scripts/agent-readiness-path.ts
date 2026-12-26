// Prints the public path of the newest published post, using the site's own URL rule.
import type { Entry, Language, SiteSettings } from "../web/src/lib/cms";
import { entryPath } from "../web/src/lib/paths";

const base = process.env.CMS_API_URL;
async function get<T>(path: string): Promise<T> {
  const response = await fetch(new URL(path, base));
  if (!response.ok) throw new Error(`${path}: ${response.status}`);
  return ((await response.json()) as { data: T }).data;
}

const [entries, languages, settings] = await Promise.all([
  get<Entry[]>("/api/public/v1/entries?type=post"),
  get<Language[]>("/api/public/v1/languages"),
  get<SiteSettings>("/api/public/v1/settings"),
]);
const entry = entries[0];
if (!entry) throw new Error("no published posts found; seed one or pass a content path");
process.stdout.write(entryPath(entry, languages, settings));

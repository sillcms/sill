// Site-wide values from the CMS settings, falling back to the SITE_* env the
// site used before settings existed.
import type { AnalyticsSettings, HomeRef, SiteSettings } from "./cms";

export function envSiteName(): string {
  return process.env.SITE_NAME ?? import.meta.env?.SITE_NAME ?? "Sill";
}

export function siteNameFor(settings: SiteSettings | undefined, lang: string, fallback = envSiteName()): string {
  return settings?.languages[lang]?.site_name || fallback;
}

export function homeFor(settings: SiteSettings | undefined, lang: string): HomeRef {
  return settings?.languages[lang]?.home ?? { type: "page", slug: "home" };
}

export function verificationMeta(settings: SiteSettings | undefined): { name: string; content: string }[] {
  const out: { name: string; content: string }[] = [];
  if (settings?.google_site_verification) out.push({ name: "google-site-verification", content: settings.google_site_verification });
  if (settings?.bing_site_verification) out.push({ name: "msvalidate.01", content: settings.bing_site_verification });
  return out;
}

export function analyticsFor(settings: SiteSettings | undefined): AnalyticsSettings | null {
  const analytics = settings?.analytics;
  return analytics?.provider === "plausible" && analytics.site_id ? analytics : null;
}

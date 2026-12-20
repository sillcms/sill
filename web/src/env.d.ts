/// <reference types="astro/client" />
interface ImportMetaEnv {
  readonly CMS_API_URL?: string;
  readonly OUTPUT?: string;
  readonly SITE_NOINDEX?: string;
  readonly SITE_THEME?: string;
  readonly SITE_NAME?: string;
  readonly SITE_DESCRIPTION?: string;
  readonly SITE_LOGO_URL?: string;
  readonly SITE_TWITTER?: string;
  readonly NOT_FOUND_BEACON_URL?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

// Astro's JSX types do not know the focusgroup attribute yet.
declare namespace astroHTML.JSX {
  interface HTMLAttributes {
    focusgroup?: string | undefined | null;
  }
}

// tsc cannot read Astro components; astro check applies their real prop types.
declare module "*.astro" {
  const component: (props: any) => any;
  export default component;
}

declare namespace App {
  interface Locals {
    /** The AI usage of the entry this response rendered; the middleware sets its Content-Signal from it. */
    entryAIUsage?: import("./lib/aipolicy").EntryAIUsage | undefined;
    /** Globals fetched for this request, by language, shared by the route and its layout (lib/globals.ts). */
    globals?: Map<string, Promise<Record<string, unknown>>>;
  }
}

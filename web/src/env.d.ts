/// <reference types="astro/client" />
interface ImportMetaEnv {
  readonly CMS_API_URL?: string;
  readonly CMS_PUBLIC_TOKEN?: string;
  readonly OUTPUT?: string;
  readonly SITE_NOINDEX?: string;
  readonly SITE_THEME?: string;
  readonly SITE_NAME?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

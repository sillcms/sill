interface ImportMetaEnv {
  readonly CMS_API_URL?: string;
  readonly CMS_PUBLIC_TOKEN?: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
}

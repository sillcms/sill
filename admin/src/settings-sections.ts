export const settingsSections = [
  { id: 'general', label: 'General', to: '/settings', description: 'The name, address and time zone for your site.' },
  { id: 'theme', label: 'Theme', to: '/settings/theme', description: 'How your site looks: the theme, its colour, logo and texts.' },
  { id: 'languages', label: 'Languages', to: '/settings/languages', description: 'The languages your site serves and which one comes first.' },
  { id: 'globals', label: 'Globals', to: '/settings/globals', description: 'Site-wide fields such as the phone, address and footer text, per language.' },
  { id: 'seo', label: 'SEO defaults', to: '/settings/seo', description: 'What search engines and share cards see when an entry leaves a field empty.' },
  { id: 'editorial', label: 'Editorial', to: '/settings/editorial', description: 'How entries are written, and how drafts are reviewed before they go live.' },
  { id: 'publishing', label: 'Publishing', to: '/settings/publishing', description: 'Scheduling, rendering and language fallback.' },
  { id: 'agents', label: 'Agents', to: '/settings/agents', description: 'How AI assistants and search engines find and read your site.' },
  { id: 'cache', label: 'Cache', to: '/settings/cache', description: 'How long a stored copy of each page is served before it is rendered again.' },
] as const;

export type SettingsSection = Exclude<typeof settingsSections[number]['id'], 'theme' | 'languages' | 'globals' | 'agents'>;

export function settingSection(key: string): typeof settingsSections[number]['id'] {
  if (key === 'theme') return 'theme';
  if (key === 'default_language') return 'languages';
  if (key === 'require_approval' || key === 'writing_brief' || key.startsWith('comments')) return 'editorial';
  if (key === 'scheduled_publishing' || key === 'render_mode' || key.startsWith('language_fallback')) return 'publishing';
  if (key.startsWith('cache_lifetime_seconds')) return 'cache';
  if (key === 'description' || key.endsWith('.description') || key.startsWith('seo_templates') ||
    key === 'default_share_image_id' || key === 'site_icon_id' || key.endsWith('_site_verification') || key === 'robots_txt') return 'seo';
  return 'general';
}

export function settingDestination(key: string): string {
  return settingsSections.find((section) => section.id === settingSection(key))?.to ?? '/settings';
}

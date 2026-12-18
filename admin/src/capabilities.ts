// Mirrors auth.RoleCapabilities in api/internal/auth/auth.go for the
// capabilities the admin hides screens by; the session carries the role but
// not its capabilities.
export type Capability =
  | 'media:upload'
  | 'menus:manage'
  | 'terms:manage'
  | 'entries:edit_any'
  | 'redirects:manage'
  | 'users:manage'
  | 'settings:manage'
  | 'deploys:manage'
  | 'deploys:run'
  | 'cache:purge_paths'
  | 'integrations:read'
  | 'backups:manage'
  | 'exports:manage'
  | 'imports:manage'
  | 'tokens:manage_any'
  | 'webhooks:manage';

const ROLE_CAPABILITIES: Record<string, readonly Capability[]> = {
  contributor: [],
  author: ['media:upload'],
  editor: ['media:upload', 'menus:manage', 'terms:manage', 'entries:edit_any', 'redirects:manage', 'integrations:read', 'deploys:run', 'cache:purge_paths'],
  administrator: ['media:upload', 'menus:manage', 'terms:manage', 'entries:edit_any', 'redirects:manage', 'users:manage', 'settings:manage', 'deploys:manage', 'deploys:run', 'cache:purge_paths', 'integrations:read', 'backups:manage', 'exports:manage', 'imports:manage', 'tokens:manage_any', 'webhooks:manage'],
};

export function can(role: string, capability: Capability): boolean {
  return ROLE_CAPABILITIES[role]?.includes(capability) ?? false;
}

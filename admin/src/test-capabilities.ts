import type { Profile } from './api';
import { ROLE_NAMES } from './users';

// Test fixtures only: what GET /admin/session returns as `capabilities` for
// each role, as auth.RoleCapabilities in api/internal/auth/auth.go defines it.
// The admin never uses this; it reads the session.
const CONTRIBUTOR = ['entries:read', 'entries:create', 'entries:edit_own', 'entries:delete_own', 'tokens:manage_own', 'preferences:manage_own'];
const AUTHOR = [...CONTRIBUTOR, 'entries:publish_own', 'media:upload'];
const EDITOR = [
  ...AUTHOR,
  'entries:edit_any',
  'entries:publish_any',
  'entries:delete_any',
  'redirects:manage',
  'media:manage_any',
  'menus:manage',
  'terms:manage',
  'integrations:read',
  'deploys:run',
  'cache:purge_paths',
];
const ADMINISTRATOR = [
  ...EDITOR,
  'users:manage',
  'tokens:manage_any',
  'deploys:manage',
  'settings:manage',
  'webhooks:manage',
  'backups:manage',
  'exports:manage',
  'imports:manage',
];

const BY_ROLE: Record<Profile['role'], string[]> = {
  contributor: CONTRIBUTOR,
  author: AUTHOR,
  editor: EDITOR,
  administrator: ADMINISTRATOR,
};

export function capabilitiesFor(role: Profile['role']): string[] {
  return [...BY_ROLE[role]].sort();
}

// An unknown role holds nothing.
export function holder(role: string): { capabilities: string[] } {
  const known = ROLE_NAMES.find((r) => r === role);
  return { capabilities: known ? capabilitiesFor(known) : [] };
}

// What the session lists once publishing was withdrawn from the user.
export function withoutPublishing(role: Profile['role']): { capabilities: string[] } {
  return { capabilities: capabilitiesFor(role).filter((c) => !c.startsWith('entries:publish_')) };
}

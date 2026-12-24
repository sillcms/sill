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

// What the session's `edits_own_published` says per role: everyone but a
// contributor may edit their own entry after it leaves draft.
export function editsOwnPublished(role: Profile['role']): boolean {
  return role !== 'contributor';
}

// An unknown role holds nothing.
export function holder(role: string): { capabilities: string[]; edits_own_published: boolean } {
  const known = ROLE_NAMES.find((r) => r === role);
  return { capabilities: known ? capabilitiesFor(known) : [], edits_own_published: known ? editsOwnPublished(known) : false };
}

// What the session lists once publishing was withdrawn from the user.
export function withoutPublishing(role: Profile['role']): { capabilities: string[]; edits_own_published: boolean } {
  return { capabilities: capabilitiesFor(role).filter((c) => !c.startsWith('entries:publish_')), edits_own_published: editsOwnPublished(role) };
}

// A signed-in user of the role, as GET /admin/session returns it.
export function profileFor(role: Profile['role']): Profile {
  return {
    id: 'u1',
    email: 'user@example.com',
    name: 'User',
    role,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    display_name: '',
    time_zone: '',
    theme: 'system',
    avatar_media_id: null,
    avatar_url: null,
    email_managed_by: null,
    password_change_due: false,
    password_age_days: null,
    can_publish: true,
    capabilities: capabilitiesFor(role),
    edits_own_published: editsOwnPublished(role),
  };
}

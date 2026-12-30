import type { Profile } from './api';
import type { RoleCapability, RoleDetails, RoleList } from './roles';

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
  'comments:moderate',
];
const ADMINISTRATOR = [
  ...EDITOR,
  'users:manage',
  'tokens:manage_any',
  'deploys:manage',
  'settings:manage',
  'webhooks:manage',
  'integrations:manage',
  'backups:manage',
  'exports:manage',
  'imports:manage',
  'audit:read',
];

const BY_ROLE: Record<string, string[]> = {
  contributor: CONTRIBUTOR,
  author: AUTHOR,
  editor: EDITOR,
  administrator: ADMINISTRATOR,
};

export function capabilitiesFor(role: Profile['role']): string[] {
  return [...(BY_ROLE[role] ?? [])].sort();
}

export const ROLE_NAMES = ['administrator', 'editor', 'author', 'contributor'] as const;

// A role as GET /admin/roles returns it; without capabilities it is a built-in one.
export function roleFixture(key: string, label: string, capabilities?: string[], people = 0): RoleDetails {
  return {
    key,
    label,
    description: `What ${label} is for`,
    built_in: !capabilities,
    capabilities: capabilities ?? capabilitiesFor(key),
    people,
    open_invites: 0,
    updated_at: '2026-12-01T00:00:00Z',
  };
}

const needs = (capability: string, ...requires: string[]): RoleCapability => ({ capability, requires, always: false });

// GET /admin/roles with the built-in roles, then the given ones.
export function roleList(...custom: RoleDetails[]): RoleList {
  return {
    data: [
      roleFixture('administrator', 'Administrator'),
      roleFixture('editor', 'Editor'),
      roleFixture('author', 'Author'),
      roleFixture('contributor', 'Contributor'),
      ...custom,
    ],
    assignable: [
      { capability: 'entries:read', requires: [], always: true },
      needs('entries:create', 'entries:edit_own'),
      needs('entries:edit_own'),
      needs('entries:publish_own', 'entries:edit_own'),
      needs('entries:delete_own', 'entries:edit_own'),
      needs('entries:edit_any', 'entries:edit_own'),
      needs('entries:publish_any', 'entries:publish_own', 'entries:edit_any'),
      needs('entries:delete_any', 'entries:delete_own', 'entries:edit_any'),
      needs('media:upload'),
      needs('media:manage_any', 'media:upload'),
      needs('comments:moderate'),
      needs('menus:manage'),
      { capability: 'tokens:manage_own', requires: [], always: true },
    ],
  };
}

// What the session's `edits_own_published` says per role: everyone but a
// contributor may edit their own entry after it leaves draft.
export function editsOwnPublished(role: Profile['role']): boolean {
  return role !== 'contributor';
}

// An unknown role holds nothing.
export function holder(role: string): { capabilities: string[]; edits_own_published: boolean } {
  return { capabilities: capabilitiesFor(role), edits_own_published: role in BY_ROLE && editsOwnPublished(role) };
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

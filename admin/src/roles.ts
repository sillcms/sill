import { queryOptions } from '@tanstack/react-query';
import { z } from 'zod';
import type { components, operations } from '../../web/src/lib/api/admin-schema';
import { api } from './api';
import type { Capability } from './capabilities';

export type Role = components['schemas']['Role'];
export type RoleDetails = components['schemas']['RoleDetails'];
export type RoleCapability = components['schemas']['RoleCapability'];
export type RoleInput = components['schemas']['RoleInput'];
export type RoleList = operations['listRoles']['responses'][200]['content']['application/json'];

export const roleKeys = {
  all: ['roles'] as const,
  list: () => [...roleKeys.all, 'list'] as const,
};

export const rolesQuery = queryOptions({
  queryKey: roleKeys.list(),
  queryFn: ({ signal }) => api<RoleList>('/roles', { signal }),
});

export function createRole(input: RoleInput) {
  return api<{ data: RoleDetails }>('/roles', { method: 'POST', body: JSON.stringify(input) }).then((r) => r.data);
}

export function updateRole(key: Role, input: RoleInput) {
  return api<{ data: RoleDetails }>(`/roles/${encodeURIComponent(key)}`, { method: 'PUT', body: JSON.stringify(input) }).then((r) => r.data);
}

// updatedAt is that of the role that was seen: its key is free for a new role
// once it is deleted.
export function deleteRole(key: Role, updatedAt: string) {
  return api<void>(`/roles/${encodeURIComponent(key)}?${new URLSearchParams({ updated_at: updatedAt })}`, { method: 'DELETE' });
}

type Roles = readonly RoleDetails[] | undefined;

// Another administrator can add, rename or delete a role while this page is
// open, so a list never relies on finding one: the key stands in for the name.
export function roleLabel(roles: Roles, key: Role): string {
  return roles?.find((r) => r.key === key)?.label ?? (key || 'Deleted role');
}

// The choices of a role picker. current stays a choice when the list lacks it.
export function roleOptions(roles: Roles, current?: Role): { value: Role; label: string }[] {
  const options = (roles ?? []).map((r) => ({ value: r.key, label: r.label }));
  if (current && !options.some((o) => o.value === current)) options.push({ value: current, label: current });
  return options;
}

// Whether a role's publishing can be switched for one person, as the API
// validates it: administrators always publish, a role without the permission
// never does, and from the others it can be withdrawn. This describes the role
// being picked for someone else, not what the signed-in user may do.
function publishingOf(role: RoleDetails | undefined): 'never' | 'always' | 'withdrawable' {
  if (role?.key === 'administrator') return 'always';
  return role?.capabilities.includes('entries:publish_own') ? 'withdrawable' : 'never';
}

export function publishingIsWithdrawable(role: RoleDetails | undefined): boolean {
  return publishingOf(role) === 'withdrawable';
}

// The server rejects a switch that the role does not have, so a form follows the role.
export function publishingFor(role: RoleDetails | undefined, canPublish: boolean): boolean {
  const publishing = publishingOf(role);
  return publishing === 'withdrawable' ? canPublish : publishing === 'always';
}

export function roleChangeSummary(name: string, from: string, to: string): string {
  return `${name} goes from ${from} to ${to}. This signs them out of the admin at once.`;
}

type Permission = { capability: Capability; label: string; short: string };

// The permissions in the words of the admin, in the order to show them. Of a
// pair such as edit own and edit any, `covers` names the smaller one, which a
// summary leaves out.
const GROUPS: { title: string; items: (Permission & { covers?: Capability })[] }[] = [
  {
    title: 'Entries',
    items: [
      { capability: 'entries:create', label: 'Create entries', short: 'create' },
      { capability: 'entries:edit_own', label: 'Edit their own entries', short: 'edit their own' },
      { capability: 'entries:publish_own', label: 'Publish, schedule and trash their own entries', short: 'publish their own' },
      { capability: 'entries:delete_own', label: 'Delete their own entries for good (API and assistants)', short: 'delete their own' },
      { capability: 'entries:edit_any', label: "Edit everyone's entries", short: "edit everyone's", covers: 'entries:edit_own' },
      { capability: 'entries:publish_any', label: "Publish, schedule and trash everyone's entries", short: "publish everyone's", covers: 'entries:publish_own' },
      { capability: 'entries:delete_any', label: "Delete everyone's entries for good (API and assistants)", short: "delete everyone's", covers: 'entries:delete_own' },
    ],
  },
  {
    title: 'Media',
    items: [
      { capability: 'media:upload', label: 'Upload files and change their own', short: 'upload and change their own' },
      { capability: 'media:manage_any', label: "Change and delete everyone's files", short: "upload, and change everyone's", covers: 'media:upload' },
    ],
  },
  {
    title: 'Site',
    items: [
      { capability: 'menus:manage', label: 'Manage menus', short: 'menus' },
      { capability: 'terms:manage', label: 'Manage categories and tags', short: 'categories and tags' },
      { capability: 'redirects:manage', label: 'Manage redirects', short: 'redirects' },
      { capability: 'integrations:read', label: 'See integrations and visitor numbers', short: 'see integrations' },
      { capability: 'deploys:run', label: 'Rebuild the site', short: 'rebuilds' },
      { capability: 'cache:purge_paths', label: 'Clear single pages from the cache', short: 'clear single cached pages' },
      { capability: 'comments:moderate', label: "Moderate comments, see their senders' email addresses, and delete all comments from an address", short: 'moderate comments' },
    ],
  },
  {
    title: 'Administration',
    items: [
      { capability: 'users:manage', label: 'Manage users and roles', short: 'users and roles' },
      { capability: 'tokens:manage_any', label: "Manage everyone's API tokens", short: "everyone's tokens" },
      { capability: 'settings:manage', label: 'Change settings', short: 'settings' },
      { capability: 'webhooks:manage', label: 'Manage webhooks', short: 'webhooks' },
      { capability: 'integrations:manage', label: 'Manage integrations', short: 'integrations' },
      { capability: 'deploys:manage', label: 'Manage deploys', short: 'deploys' },
      { capability: 'backups:manage', label: 'Manage backups', short: 'backups' },
      { capability: 'exports:manage', label: 'Manage exports', short: 'exports' },
      { capability: 'imports:manage', label: 'Manage imports', short: 'imports' },
      { capability: 'audit:read', label: 'Read the audit log', short: 'audit log' },
    ],
  },
];

export type RoleArea = { title: string; text: string };

// What a role may do, one line per area: "Entries: create, edit everyone's".
export function roleAreas(capabilities: readonly string[]): RoleArea[] {
  return GROUPS.flatMap(({ title, items }) => {
    const held = items.filter((i) => capabilities.includes(i.capability));
    const covered = held.map((i) => i.covers);
    const text = held.filter((i) => !covered.includes(i.capability)).map((i) => i.short).join(', ');
    return text ? [{ title, text }] : [];
  });
}

export type RoleChoice = { capability: string; label: string };

// The permissions to choose from, by area. The server says which a custom role
// may hold; one that this version of the admin has no words for shows its name.
export function roleChoices(assignable: readonly RoleCapability[]): { title: string; choices: RoleChoice[] }[] {
  const offered = assignable.filter((a) => !a.always).map((a) => a.capability);
  const known = GROUPS.map(({ title, items }) => ({
    title,
    choices: items.filter((i) => offered.includes(i.capability)).map((i): RoleChoice => ({ capability: i.capability, label: i.label })),
  }));
  const named = known.flatMap((g) => g.choices.map((c) => c.capability));
  const other = offered.filter((c) => !named.includes(c)).map((c) => ({ capability: c, label: c }));
  return [...known, { title: 'Other', choices: other }].filter((g) => g.choices.length > 0);
}

// The capabilities after one is switched. Switching one on adds what it needs,
// and switching one off removes what needs it, because the server refuses a
// role that has one without the other.
export function switchCapability(assignable: readonly RoleCapability[], held: readonly string[], capability: string, on: boolean): string[] {
  const next = new Set(held);
  const visit = (c: string) => {
    if (on) next.add(c);
    else next.delete(c);
    const linked = on
      ? (assignable.find((a) => a.capability === c)?.requires ?? [])
      : assignable.filter((a) => a.requires.includes(c)).map((a) => a.capability);
    for (const other of linked) if (next.has(other) !== on) visit(other);
  };
  visit(capability);
  return [...next];
}

const MAX_LABEL = 60;
const MAX_DESCRIPTION = 300;

// The API's limits, and nothing stricter. It counts code points, so an emoji is one.
export const RoleSchema = z.object({
  label: z
    .string()
    .trim()
    .min(1, 'Enter a name.')
    .refine((label) => [...label].length <= MAX_LABEL, `Enter at most ${MAX_LABEL} characters.`),
  description: z
    .string()
    .trim()
    .refine((description) => [...description].length <= MAX_DESCRIPTION, `Enter at most ${MAX_DESCRIPTION} characters.`),
  capabilities: z.array(z.string()),
});
export type RoleValues = z.infer<typeof RoleSchema>;
export const roleFields = ['label', 'description', 'capabilities'] as const;

// A copy starts with what a custom role may hold of the original. When that is
// not all of it, the description would promise too much, so the copy has none.
export function copyOfRole(role: RoleDetails, assignable: readonly RoleCapability[]): RoleValues {
  const capabilities = role.capabilities.filter((c) => assignable.some((a) => a.capability === c));
  return {
    label: [...`Copy of ${role.label}`].slice(0, MAX_LABEL).join(''),
    description: capabilities.length === role.capabilities.length ? role.description : '',
    capabilities,
  };
}

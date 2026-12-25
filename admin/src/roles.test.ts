/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import {
  copyOfRole,
  publishingFor,
  publishingIsWithdrawable,
  roleAreas,
  roleChangeSummary,
  roleChoices,
  roleLabel,
  roleOptions,
  RoleSchema,
  switchCapability,
} from './roles';
import { capabilitiesFor, roleFixture, roleList } from './test-capabilities';

const { data: builtIn, assignable } = roleList();
const role = (key: string) => builtIn.find((r) => r.key === key);

describe('a role that is not on the list', () => {
  test('is shown by its key and stays a choice', () => {
    expect(roleLabel(builtIn, 'desk')).toBe('desk');
    expect(roleLabel(undefined, 'desk')).toBe('desk');
    expect(roleOptions(builtIn, 'desk').at(-1)).toEqual({ value: 'desk', label: 'desk' });
    expect(roleOptions(builtIn, 'editor').map((o) => o.value)).toEqual(['administrator', 'editor', 'author', 'contributor']);
  });
  test('of a closed invite reads as deleted', () => {
    expect(roleLabel(builtIn, '')).toBe('Deleted role');
  });
});

describe('publishingFor', () => {
  test('a role that cannot publish never does and an administrator always does', () => {
    expect(publishingFor(role('contributor'), true)).toBe(false);
    expect(publishingFor(role('administrator'), false)).toBe(true);
    expect(publishingFor(undefined, true)).toBe(false);
  });
  test('the others keep the switch as it is, custom roles too', () => {
    expect(publishingFor(role('editor'), false)).toBe(false);
    expect(publishingFor(role('author'), true)).toBe(true);
    expect(publishingFor(roleFixture('desk', 'Desk', ['entries:edit_own', 'entries:publish_own']), true)).toBe(true);
    expect(publishingIsWithdrawable(roleFixture('reviewer', 'Reviewer', ['entries:edit_own', 'entries:edit_any']))).toBe(false);
  });
});

test('roleChangeSummary names the user, both roles and the sign-out', () => {
  expect(roleChangeSummary('Dana', 'Administrator', 'Desk')).toBe('Dana goes from Administrator to Desk. This signs them out of the admin at once.');
});

describe('switchCapability', () => {
  test('switching one on adds all that it needs', () => {
    expect(switchCapability(assignable, [], 'entries:publish_any', true).sort()).toEqual([
      'entries:edit_any',
      'entries:edit_own',
      'entries:publish_any',
      'entries:publish_own',
    ]);
  });
  test('switching one off removes all that needs it and nothing else', () => {
    const held = ['entries:create', 'entries:edit_own', 'entries:publish_own', 'entries:edit_any', 'entries:publish_any', 'menus:manage'];
    expect(switchCapability(assignable, held, 'entries:publish_own', false).sort()).toEqual([
      'entries:create',
      'entries:edit_any',
      'entries:edit_own',
      'menus:manage',
    ]);
    expect(switchCapability(assignable, held, 'entries:edit_own', false)).toEqual(['menus:manage']);
  });
});

test('roleAreas leaves out the smaller of two permissions', () => {
  expect(roleAreas(capabilitiesFor('contributor'))).toEqual([{ title: 'Entries', text: 'create, edit their own, delete their own' }]);
  expect(roleAreas(capabilitiesFor('editor'))[0]).toEqual({ title: 'Entries', text: "create, edit everyone's, publish everyone's, delete everyone's" });
});

test('roleChoices offers what the server allows and names what it does not know', () => {
  const groups = roleChoices([...assignable, { capability: 'forms:manage', requires: [], always: false }]);
  const offered = groups.flatMap((g) => g.choices.map((c) => c.capability));
  expect(offered).not.toContain('entries:read');
  expect(offered).not.toContain('users:manage');
  expect(groups.at(-1)).toEqual({ title: 'Other', choices: [{ capability: 'forms:manage', label: 'forms:manage' }] });
});

test('a copy of the administrator role holds only what a custom role may', () => {
  const administrator = role('administrator');
  if (!administrator) throw new Error('no administrator role');
  const copy = copyOfRole(administrator, assignable);
  expect(copy.label).toBe('Copy of Administrator');
  expect(copy.capabilities).toContain('entries:publish_any');
  expect(copy.capabilities).not.toContain('users:manage');
});

test('a copy has the description only when it may do all that the original does', () => {
  const administrator = role('administrator');
  const contributor = role('contributor');
  if (!administrator || !contributor) throw new Error('a built-in role is missing');
  expect(copyOfRole(administrator, assignable).description).toBe('');
  const all = contributor.capabilities.map((capability) => ({ capability, requires: [], always: false }));
  expect(copyOfRole(contributor, all).description).toBe(contributor.description);
});

test('the limits count characters as the API does', () => {
  const values = (label: string, description: string) => RoleSchema.safeParse({ label, description, capabilities: [] }).success;
  expect(values('📰'.repeat(60), '📰'.repeat(300))).toBe(true);
  expect(values('📰'.repeat(61), '')).toBe(false);
  expect(values('Desk', 'x'.repeat(301))).toBe(false);
  expect(copyOfRole(roleFixture('news', '📰'.repeat(60), []), assignable).label).toBe(`Copy of ${'📰'.repeat(52)}`);
});

// Every capability the API knows has words here, or the Roles screen would
// leave it out of what a role may do.
test('every capability of the administrator role is shown', async () => {
  const src = await Bun.file(new URL('./roles.ts', import.meta.url)).text();
  const always = ['entries:read', 'tokens:manage_own', 'preferences:manage_own'];
  for (const c of capabilitiesFor('administrator')) if (!always.includes(c)) expect(src, c).toContain(`capability: '${c}'`);
});

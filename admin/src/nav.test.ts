/// <reference types="bun" />
import { publishStateKeys } from './publish-state-query';
import { holder } from './test-capabilities';
import { QueryClient } from '@tanstack/react-query';
import { describe, expect, test } from 'bun:test';
import type { ContentModel } from './content-model';
import { entryKeys } from './entries';
import {
  type AdminSite,
  activeItem,
  contentLanguage,
  crumbs,
  entryIdFromPath,
  invalidateEntryWrites,
  navGroups,
  shellKeys,
  shellLanguage,
} from './nav';
import { BUILT_IN_MODEL, EVENT_MODEL, EVENT_TYPE, TAXONOMY_MODEL } from './test-content-model';

const counts = { lang: 'en', pages: 12, posts: 48, assigned_to_me: null, open_comments: null };

function ids(role: string) {
  return navGroups(holder(role), counts).flatMap((g) => g.items.map((i) => i.id));
}

describe('navGroups', () => {
  test('an administrator sees users and redirects', () => {
    expect(ids('administrator')).toContain('users');
    expect(ids('administrator')).toContain('redirects');
  });

  test('only an administrator sees language, security and audit settings', () => {
    expect(ids('administrator')).toContain('settings');
    expect(ids('administrator')).toContain('languages');
    expect(ids('administrator')).toContain('security');
    expect(ids('administrator')).toContain('audit-log');
    expect(ids('editor')).not.toContain('settings');
    expect(ids('editor')).not.toContain('languages');
    expect(ids('editor')).not.toContain('security');
    expect(ids('editor')).not.toContain('audit-log');
  });

  test('editors and administrators see Publishing; authors and contributors do not', () => {
    expect(ids('administrator')).toContain('publishing');
    expect(ids('editor')).toContain('publishing');
    expect(ids('author')).not.toContain('publishing');
    expect(ids('contributor')).not.toContain('publishing');
  });

  test.each(['deploys:run', 'deploys:manage', 'cache:purge_paths', 'settings:manage'])(
    'a token with only %s shows the Publishing item',
    (capability) => {
      const items = navGroups({ capabilities: [capability] }, counts).flatMap((g) => g.items.map((i) => i.id));
      expect(items).toContain('publishing');
    },
  );

  test('a token with no publishing capability hides the Publishing item', () => {
    const items = navGroups({ capabilities: ['entries:read'] }, counts).flatMap((g) => g.items.map((i) => i.id));
    expect(items).not.toContain('publishing');
  });

  test('comments:moderate alone shows Comments, and entries:read alone does not', () => {
    expect(navGroups({ capabilities: ['comments:moderate'] }, counts).flatMap((g) => g.items.map((i) => i.id))).toContain('comments');
    expect(navGroups({ capabilities: ['entries:read'] }, counts).flatMap((g) => g.items.map((i) => i.id))).not.toContain('comments');
  });

  test('the Comments item carries the pending count', () => {
    const item = navGroups(holder('editor'), counts, undefined, 7).flatMap((g) => g.items).find((i) => i.id === 'comments');
    expect(item?.count).toBe(7);
  });

  test('an author sees neither users nor redirects', () => {
    expect(ids('author')).not.toContain('users');
    expect(ids('author')).not.toContain('redirects');
  });

  test('an editor sees every content screen but not users', () => {
    expect(ids('editor')).toEqual(['home', 'board', 'calendar', 'releases', 'pages', 'posts', 'comments', 'media', 'menus', 'terms', 'redirects', 'translations', 'tokens', 'integrations', 'publishing']);
  });

  // Each hidden item's screen reads an endpoint the role is refused:
  // menus:manage, terms:manage, entries:edit_any (translations), media:upload.
  test('an author sees media but no site screens', () => {
    expect(ids('author')).toEqual(['home', 'board', 'calendar', 'releases', 'pages', 'posts', 'media', 'tokens']);
  });

  test('a contributor sees only entries and tokens', () => {
    expect(ids('contributor')).toEqual(['home', 'board', 'calendar', 'releases', 'pages', 'posts', 'tokens']);
  });

  test('an unknown role sees nothing it would need a capability for', () => {
    expect(ids('subscriber')).toEqual(['home', 'board', 'calendar', 'releases', 'pages', 'posts', 'tokens']);
  });

  test('operational tools remain administrator-only while editors can read integrations', () => {
    expect(ids('administrator')).toContain('tools');
    expect(ids('administrator')).toContain('integrations');
    for (const role of ['editor', 'author', 'contributor']) expect(ids(role)).not.toContain('tools');
    for (const role of ['author', 'contributor']) expect(ids(role)).not.toContain('integrations');
  });

  test('pages and posts carry their counts', () => {
    const items = navGroups(holder('editor'), counts).flatMap((g) => g.items);
    expect(items.find((i) => i.id === 'pages')?.count).toBe(12);
    expect(items.find((i) => i.id === 'posts')?.count).toBe(48);
  });
});

describe('declared content types', () => {
  const groups = navGroups(holder('editor'), counts, EVENT_MODEL);
  const items = groups.flatMap((g) => g.items).filter((i) => i.to === '/entries');

  test('each type is listed by its label and icon, after pages and posts', () => {
    expect(items.map((i) => [i.label, i.type, i.icon, i.lucide, i.count])).toEqual([
      ['Pages', 'page', 'page', undefined, 12],
      ['Posts', 'post', 'post', undefined, 48],
      ['Events', 'event', 'page', 'calendar-days', undefined],
      ['People', 'person', 'page', 'user-round', undefined],
    ]);
  });

  test('a type the code no longer declares is not listed', () => {
    const left = navGroups(holder('editor'), counts, { model_hash: 'c', types: [EVENT_TYPE] }).flatMap((g) => g.items);
    expect(left.filter((i) => i.to === '/entries').map((i) => i.label)).toEqual(['Events']);
  });

  test('its list, a new entry and an entry belong to its item', () => {
    expect(activeItem(groups, '/entries', 'event')?.label).toBe('Events');
    expect(crumbs(groups, '/entries/new', 'event')).toEqual([{ label: 'Events', to: '/entries?type=event' }, { label: 'New event' }]);
    expect(crumbs(groups, '/entries/abc', 'event', 'Meetup')).toEqual([{ label: 'Events', to: '/entries?type=event' }, { label: 'Meetup' }]);
  });
});

describe('declared taxonomies', () => {
  const terms = (role: string, model?: ContentModel) =>
    navGroups(holder(role), counts, model).flatMap((g) => g.items).filter((i) => i.to === '/terms').map((i) => i.label);

  test('the terms item is named Taxonomies once one is declared', () => {
    expect(terms('editor', TAXONOMY_MODEL)).toEqual(['Taxonomies']);
    expect(crumbs(navGroups(holder('editor'), counts, TAXONOMY_MODEL), '/terms', undefined)).toEqual([{ label: 'Taxonomies' }]);
  });

  test.each([
    ['no declaration', { ...BUILT_IN_MODEL, taxonomies: [] }],
    ['a model cached without the list', BUILT_IN_MODEL],
    ['no model yet', undefined],
  ])('with %s it keeps its name', (_, model) => {
    expect(terms('editor', model)).toEqual(['Categories and tags']);
  });

  test('a user without terms:manage has no such item', () => {
    const groups = navGroups(holder('author'), counts, TAXONOMY_MODEL);
    expect(terms('author', TAXONOMY_MODEL)).toEqual([]);
    // Opened by its address, the page is named as its title is.
    expect(crumbs(groups, '/terms', undefined, undefined, TAXONOMY_MODEL)).toEqual([{ label: 'Taxonomies' }]);
    expect(crumbs(groups, '/terms', undefined, undefined, BUILT_IN_MODEL)).toEqual([{ label: 'Categories and tags' }]);
  });
});

describe('activeItem', () => {
  const groups = navGroups(holder('administrator'), counts);

  test('home matches only the root', () => {
    expect(activeItem(groups, '/', undefined)?.id).toBe('home');
    expect(activeItem(groups, '/media', undefined)?.id).toBe('media');
  });

  test('pages and posts differ by type', () => {
    expect(activeItem(groups, '/entries', 'post')?.id).toBe('posts');
    expect(activeItem(groups, '/entries', 'page')?.id).toBe('pages');
    expect(activeItem(groups, '/entries', undefined)).toBeUndefined();
  });

  test('a page below a section keeps the section active', () => {
    expect(activeItem(groups, '/menus/abc', undefined)?.id).toBe('menus');
    expect(activeItem(groups, '/menusx', undefined)).toBeUndefined();
  });

  test('the nested languages screen activates Languages rather than Settings', () => {
    expect(activeItem(groups, '/settings', undefined)?.id).toBe('settings');
    expect(activeItem(groups, '/settings/languages', undefined)?.id).toBe('languages');
    expect(activeItem(groups, '/settings/audit-log', undefined)?.id).toBe('audit-log');
  });
});

describe('crumbs', () => {
  const groups = navGroups(holder('administrator'), counts);

  test('a list page is one crumb', () => {
    expect(crumbs(groups, '/entries', 'post')).toEqual([{ label: 'Posts' }]);
    expect(crumbs(groups, '/', undefined)).toEqual([{ label: 'Home' }]);
  });

  test('settings pages show the settings section rather than an Edit placeholder', () => {
    expect(crumbs(groups, '/settings/languages', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'Languages' }]);
    expect(crumbs(groups, '/settings', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'General' }]);
    expect(crumbs(groups, '/settings/seo', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'SEO defaults' }]);
    expect(crumbs(groups, '/settings/editorial', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'Editorial' }]);
    expect(crumbs(groups, '/settings/publishing', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'Publishing' }]);
    expect(crumbs(groups, '/settings/audit-log', undefined)).toEqual([{ label: 'Settings', to: '/settings' }, { label: 'Audit log' }]);
  });

  test('account security pages name their destination', () => {
    expect(crumbs(groups, '/account/sign-in', undefined)).toEqual([{ label: 'Your account', to: '/account' }, { label: 'Password and sign-in' }]);
    expect(crumbs(navGroups(holder('author'), counts), '/account/security', undefined)).toEqual([{ label: 'Your account', to: '/account' }, { label: 'Account security' }]);
    expect(crumbs(groups, '/account/sessions', undefined)).toEqual([{ label: 'Your account', to: '/account' }, { label: 'Sessions' }]);
    expect(crumbs(groups, '/account/login-history', undefined)).toEqual([{ label: 'Your account', to: '/account' }, { label: 'Login history' }]);
  });

  test('a detail page links back to its section', () => {
    expect(crumbs(groups, '/menus/abc', undefined)).toEqual([{ label: 'Menus', to: '/menus' }, { label: 'Edit' }]);
    expect(crumbs(groups, '/entries/abc', 'post', 'Winter menu is here')).toEqual([
      { label: 'Posts', to: '/entries?type=post' },
      { label: 'Winter menu is here' },
    ]);
  });

  test('the webhooks page links back to Integrations', () => {
    expect(crumbs(groups, '/integrations/webhooks', undefined)).toEqual([{ label: 'Integrations', to: '/integrations' }, { label: 'Webhooks' }]);
    expect(crumbs(groups, '/integrations/email', undefined)).toEqual([{ label: 'Integrations', to: '/integrations' }, { label: 'Email' }]);
  });

  test('an entry editor links back to the list of its type', () => {
    expect(crumbs(groups, '/entries/abc', 'post')).toEqual([{ label: 'Posts', to: '/entries?type=post' }, { label: 'Edit' }]);
    expect(crumbs(groups, '/entries/abc', 'page')).toEqual([{ label: 'Pages', to: '/entries?type=page' }, { label: 'Edit' }]);
    expect(activeItem(groups, '/entries/abc', 'post')?.id).toBe('posts');
  });

  test('an entry review links back to its editor', () => {
    expect(crumbs(groups, '/entries/abc/review', 'post', 'Winter menu is here')).toEqual([
      { label: 'Posts', to: '/entries?type=post' },
      { label: 'Winter menu is here', to: '/entries/abc' },
      { label: 'Review' },
    ]);
  });
});

describe('entryIdFromPath', () => {
  test('matches the entry editor and review', () => {
    expect(entryIdFromPath('/entries/abc')).toBe('abc');
    expect(entryIdFromPath('/entries/abc/review')).toBe('abc');
    expect(entryIdFromPath('/entries')).toBeUndefined();
    expect(entryIdFromPath('/entries/new')).toBeUndefined();
    expect(entryIdFromPath('/entries/newer')).toBe('newer');
    expect(entryIdFromPath('/entries/abc/revisions')).toBeUndefined();
  });
});

describe('invalidateEntryWrites', () => {
  test('invalidates entry lists, shell counts and the publish state, not the shell site', () => {
    const client = new QueryClient();
    const listKey = entryKeys.list({ page: 1, perPage: 25 });
    client.setQueryData(listKey, []);
    client.setQueryData(shellKeys.counts('en'), counts);
    client.setQueryData(shellKeys.counts('de'), counts);
    client.setQueryData(shellKeys.site, {});
    client.setQueryData(publishStateKeys.all, {});

    invalidateEntryWrites(client);

    expect(client.getQueryState(listKey)?.isInvalidated).toBe(true);
    expect(client.getQueryState(shellKeys.counts('en'))?.isInvalidated).toBe(true);
    expect(client.getQueryState(shellKeys.counts('de'))?.isInvalidated).toBe(true);
    expect(client.getQueryState(shellKeys.site)?.isInvalidated).toBe(false);
    expect(client.getQueryState(publishStateKeys.all)?.isInvalidated).toBe(true);
  });
});

describe('contentLanguage', () => {
  const site: AdminSite = {
    name: 'Site',
    site_url: '',
    timezone: 'UTC',
    effective_render_mode: 'live',
    automatic_publishing: true,
    languages: [
      { code: 'en', name: 'English', direction: 'ltr', url_prefix: '', is_default: true },
      { code: 'fr', name: 'Français', direction: 'ltr', url_prefix: 'fr', is_default: false },
    ],
  };

  test('keeps a stored language the site still has', () => {
    expect(contentLanguage('fr', site)).toBe('fr');
  });

  test('drops a removed or empty language, and waits for the site', () => {
    expect(contentLanguage('de', site)).toBeUndefined();
    expect(contentLanguage('', site)).toBeUndefined();
    expect(contentLanguage('fr', undefined)).toBeUndefined();
  });

  test('shellLanguage falls back to the counts language when the site request failed', () => {
    expect(shellLanguage('fr', undefined, 'en')).toBe('en');
  });

  test('shellLanguage keeps a valid stored language, then the site default', () => {
    expect(shellLanguage('fr', site, 'en')).toBe('fr');
    expect(shellLanguage('de', site, undefined)).toBe('en');
  });
});

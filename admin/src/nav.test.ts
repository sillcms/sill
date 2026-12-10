/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { activeItem, crumbs, navGroups } from './nav';

const counts = { lang: 'en', pages: 12, posts: 48, assigned_to_me: null, open_comments: null };

function ids(role: string) {
  return navGroups(role, counts).flatMap((g) => g.items.map((i) => i.id));
}

describe('navGroups', () => {
  test('an administrator sees users and redirects', () => {
    expect(ids('administrator')).toContain('users');
    expect(ids('administrator')).toContain('redirects');
  });

  test('an author sees neither users nor redirects', () => {
    expect(ids('author')).not.toContain('users');
    expect(ids('author')).not.toContain('redirects');
  });

  test('pages and posts carry their counts', () => {
    const items = navGroups('editor', counts).flatMap((g) => g.items);
    expect(items.find((i) => i.id === 'pages')?.count).toBe(12);
    expect(items.find((i) => i.id === 'posts')?.count).toBe(48);
  });
});

describe('activeItem', () => {
  const groups = navGroups('administrator', counts);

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
});

describe('crumbs', () => {
  const groups = navGroups('administrator', counts);

  test('a list page is one crumb', () => {
    expect(crumbs(groups, '/entries', 'post')).toEqual([{ label: 'Posts' }]);
    expect(crumbs(groups, '/', undefined)).toEqual([{ label: 'Home' }]);
  });

  test('a detail page links back to its section', () => {
    expect(crumbs(groups, '/entries/abc', undefined)).toEqual([{ label: 'Entries', to: '/entries' }, { label: 'Edit' }]);
  });
});

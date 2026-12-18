/// <reference types="bun" />
import { holder } from './test-capabilities';
import { describe, expect, test } from 'bun:test';
import { canQuickEdit, quickEditInput, quickEditValues, sameIds } from './quick-edit';

const entry = {
  type: 'post' as const,
  slug: 'old-post',
  lang: 'en',
  translation_group: 'group-1',
  title: 'Old post',
  body: [],
  seo: { title: 'Search title' },
  excerpt: 'Old excerpt',
  author: { id: 'u1', name: 'Ada' },
};

describe('quickEditInput', () => {
  test('saves only the drawer fields and keeps the rest of the entry', () => {
    const input = quickEditInput(entry, { title: 'New post', slug: 'new-post', excerpt: 'New excerpt', author_id: 'u1' });
    expect(input).toEqual({
      type: 'post',
      slug: 'new-post',
      lang: 'en',
      translation_group: 'group-1',
      title: 'New post',
      body: [],
      seo: { title: 'Search title' },
      excerpt: 'New excerpt',
    });
  });

  test('sends author_id only when it changes', () => {
    const input = quickEditInput(entry, { ...quickEditValues(entry), author_id: 'u2' });
    expect(input.author_id).toBe('u2');
    expect(quickEditInput(entry, quickEditValues(entry)).author_id).toBeUndefined();
  });
});

describe('canQuickEdit', () => {
  test('matches entry edit access and stays out of the trash', () => {
    expect(canQuickEdit({ status: 'published', author: entry.author }, { id: 'u2', ...holder('editor') })).toBe(true);
    expect(canQuickEdit({ status: 'draft', author: entry.author }, { id: 'u1', ...holder('contributor') })).toBe(true);
    expect(canQuickEdit({ status: 'draft', author: entry.author }, { id: 'u2', ...holder('contributor') })).toBe(false);
    expect(canQuickEdit({ status: 'published', author: entry.author }, { id: 'u1', ...holder('contributor') })).toBe(false);
    expect(canQuickEdit({ status: 'scheduled', author: entry.author }, { id: 'u1', ...holder('author') })).toBe(true);
    expect(canQuickEdit({ status: 'trash', author: entry.author }, { id: 'u2', ...holder('administrator') })).toBe(false);
  });
});

test('sameIds compares tag selections without depending on order', () => {
  expect(sameIds(['b', 'a'], ['a', 'b'])).toBe(true);
  expect(sameIds(['a'], ['a', 'b'])).toBe(false);
});

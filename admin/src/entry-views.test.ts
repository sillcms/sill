/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { entryListParams } from './entries';
import { effectiveFilters, fetchEntryViews, startPlan, ViewConfig, type EntryView, type ViewData } from './entry-views';

const CAT = '11111111-1111-4111-8111-111111111111';

function view(id: string, config: Record<string, unknown> = {}): EntryView {
  return { id, name: id, shared: false, can_edit: true, config: ViewConfig.parse(config) };
}

describe('ViewConfig', () => {
  test('keeps a status and category and drops values that no longer parse', () => {
    const parsed = ViewConfig.parse({ status: 'published', category: CAT, tag: 'not-a-uuid', sort: 'nonsense', columns: [{ id: 'by', shown: true }] });
    expect(parsed.status).toBe('published');
    expect(parsed.category).toBe(CAT);
    expect(parsed.tag).toBeUndefined();
    expect(parsed.sort).toBeUndefined();
    expect(parsed.columns).toEqual([{ id: 'by', shown: true }]);
  });

  test('an empty config opens with no filters', () => {
    expect(ViewConfig.parse({})).toEqual({});
  });
});

test('the category filter goes to the entries list as its own parameter', () => {
  const q = entryListParams({ page: 1, perPage: 50, status: 'published', category: CAT, tag: undefined });
  expect(q.get('category')).toBe(CAT);
  expect(q.get('status')).toBe('published');
  expect(q.has('tag')).toBe(false);
});

describe('effectiveFilters', () => {
  const live = view('live', { status: 'published', category: CAT, type: 'post' });

  test('a view in the address supplies its filters, whatever else the address says', () => {
    expect(effectiveFilters({ view: 'live', status: 'draft' }, live)).toMatchObject({ status: 'published', category: CAT, type: 'post' });
  });

  test('once edited, the address filters apply and the view no longer does', () => {
    const edited = effectiveFilters({ view: 'live', modified: true, status: 'draft' }, live);
    expect(edited.status).toBe('draft');
    expect(edited.type).toBeUndefined();
    expect(effectiveFilters({ view: 'live', modified: true }, live).category).toBeUndefined();
  });

  test('no view means the address filters', () => {
    expect(effectiveFilters({ type: 'page' }, undefined).type).toBe('page');
  });
});

describe('startPlan', () => {
  const data = (over: Partial<ViewData> = {}): ViewData => ({
    views: [view('live'), view('drafts')],
    defaultId: 'drafts',
    defaultView: view('drafts'),
    canSave: true,
    canShare: false,
    ...over,
  });

  test('waits for the views', () => {
    expect(startPlan({}, undefined, false).kind).toBe('wait');
  });

  test('a view in the address wins over the default', () => {
    expect(startPlan({ view: 'live' }, data(), false).kind).toBe('stay');
  });

  test('a view that is gone is dropped', () => {
    expect(startPlan({ view: 'gone' }, data(), false).kind).toBe('drop-view');
  });

  test('the default opens an address with no filters, once', () => {
    expect(startPlan({}, data(), false)).toMatchObject({ kind: 'apply-default', view: { id: 'drafts' } });
    expect(startPlan({}, data(), true).kind).toBe('stay');
    expect(startPlan({ status: 'draft' }, data(), false).kind).toBe('stay');
  });

  test('a default outside the first page of views still applies', () => {
    expect(startPlan({}, data({ views: [], defaultView: view('far') }), false)).toMatchObject({ view: { id: 'far' } });
  });
});

describe('fetchEntryViews', () => {
  test('reads every page so the picker reaches each view, and keeps the default from the first', async () => {
    const all = Array.from({ length: 150 }, (_, i) => ({
      id: `00000000-0000-4000-8000-${String(i).padStart(12, '0')}`,
      name: `View ${i}`,
      shared: i >= 50,
      can_edit: true,
      config: {},
    }));
    const requests: string[] = [];
    const fetcher = async (url: string) => {
      requests.push(url);
      const q = new URL(url, 'http://localhost').searchParams;
      const offset = Number(q.get('offset'));
      const limit = Number(q.get('limit'));
      return new Response(
        JSON.stringify({
          data: {
            views: all.slice(offset, offset + limit),
            total: all.length,
            default_view_id: all[149]?.id,
            default_view: all[149],
            can_save: true,
            can_share: true,
          },
        }),
        { headers: { 'Content-Type': 'application/json' } },
      );
    };
    const data = await fetchEntryViews(undefined, fetcher);
    expect(data.views).toHaveLength(150);
    expect(requests).toHaveLength(2);
    expect(requests.every((r) => r.includes('limit=100'))).toBe(true);
    expect(data.defaultView?.id).toBe(all[149]?.id);
    expect(data.canShare).toBe(true);
  });
});

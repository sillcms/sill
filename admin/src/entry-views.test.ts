import { describe, expect, test } from 'bun:test';
import { ViewConfig } from './entry-views';

describe('ViewConfig', () => {
  test('keeps what a view saved and drops values that no longer parse', () => {
    const parsed = ViewConfig.parse({
      status: 'published',
      tag: 'not-a-uuid',
      sort: 'nonsense',
      columns: [{ id: 'by', shown: true }],
    });
    expect(parsed.status).toBe('published');
    expect(parsed.tag).toBeUndefined();
    expect(parsed.sort).toBeUndefined();
    expect(parsed.columns).toEqual([{ id: 'by', shown: true }]);
  });

  test('an empty config opens with no filters', () => {
    expect(ViewConfig.parse({})).toEqual({});
  });
});

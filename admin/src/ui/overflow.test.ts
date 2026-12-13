import { describe, expect, test } from 'bun:test';

// #245: nothing on an admin screen may widen the page past a 390 px phone.
// These rules are what keep wide tables scrolling inside their own frame.
const css = async (name: string) => Bun.file(new URL(name, import.meta.url)).text();

function rule(source: string, selector: string): string {
  const at = source.indexOf(`${selector} {`);
  expect(at).toBeGreaterThanOrEqual(0);
  return source.slice(at, source.indexOf('}', at));
}

describe('phone overflow (#245)', () => {
  test('the table frame contains visually hidden header labels', async () => {
    // Without a positioned frame, an absolutely placed .ui-sr label in a
    // header cell escapes the scroll box and widens the whole page.
    const wrap = rule(await css('./ui.css'), '.ui-tbl-wrap');
    expect(wrap).toContain('position: relative;');
    expect(wrap).toContain('overflow-x: auto;');
  });

  test('the screen frame can shrink below its content width', async () => {
    const page = await css('./page.css');
    expect(rule(page, '.pg')).toContain('min-width: 0;');
    expect(rule(page, '.pg-card')).toContain('min-width: 0;');
  });
});

import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { SearchBox } from './Page';
import { Pagination } from './Table';

const noop = () => {};

// Count the <button>s that can't be pressed in server-rendered markup. A loading
// page marks them aria-disabled, so the pressed one keeps the focus (#1030).
function buttons(html: string) {
  const all = html.match(/<button[^>]*>/g) ?? [];
  return { all: all.length, disabled: all.filter((b) => / disabled=""| aria-disabled="true"/.test(b)).length };
}

describe('Pagination disabled while a page loads (#279 review)', () => {
  test('compact pager disables Next while the next page is loading', () => {
    const html = renderToStaticMarkup(
      <Pagination compact disabled page={1} perPage={10} total={50} onPageChange={noop} />,
    );
    expect(buttons(html)).toEqual({ all: 2, disabled: 2 });
  });

  test('numbered pager disables every page button while loading', () => {
    const html = renderToStaticMarkup(<Pagination disabled page={2} perPage={10} total={50} onPageChange={noop} />);
    const b = buttons(html);
    expect(b.all).toBeGreaterThan(2);
    expect(b.disabled).toBe(b.all);
  });

  test('idle pager keeps Next enabled when more pages exist', () => {
    const html = renderToStaticMarkup(<Pagination compact page={1} perPage={10} total={50} onPageChange={noop} />);
    expect(buttons(html)).toEqual({ all: 2, disabled: 1 });
  });
});

describe('SearchBox maxLength (#279 review)', () => {
  test('passes the limit to a commit-on-Enter input', () => {
    const html = renderToStaticMarkup(<SearchBox label="Search" value={undefined} maxLength={200} onCommit={noop} />);
    expect(html).toContain('maxLength="200"');
  });

  test('passes the limit to a live input', () => {
    const html = renderToStaticMarkup(<SearchBox label="Search" value="" maxLength={200} onChange={noop} />);
    expect(html).toContain('maxLength="200"');
  });
});

/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { Pagination } from './Table';

function disabledCount(html: string): number {
  return html.match(/ disabled=""| aria-disabled="true"/g)?.length ?? 0;
}

describe('Pagination', () => {
  test('disabled keeps both compact controls from paging while rows are stale', () => {
    const html = renderToStaticMarkup(<Pagination page={2} perPage={25} total={100} compact disabled onPageChange={() => {}} />);
    expect(disabledCount(html)).toBe(2);
  });

  test('a middle page keeps both compact controls active', () => {
    const html = renderToStaticMarkup(<Pagination page={2} perPage={25} total={100} compact onPageChange={() => {}} />);
    expect(disabledCount(html)).toBe(0);
  });
});

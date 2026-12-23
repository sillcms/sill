/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { EntryInput } from '../entries';
import type { PTObject } from '../pt/convert';
import { type DrawnSections, thumbSrc, thumbsStale } from './section-thumbs';

const URL = 'http://site.test/preview/lp_abc/';
const input = (body: PTObject[]): EntryInput => ({ type: 'page', slug: 'home', lang: 'en', title: 'Home', body });
const drawn = (block: Record<string, unknown>): DrawnSections => ({ url: URL, expiresAt: Number.MAX_SAFE_INTEGER, renewals: 0, versions: new Map([['a/b', JSON.stringify(block)]]) });
const hero = { _type: 'sectionHero', _key: 'a/b', heading: 'H' };

test('a thumbnail frames the draft section by its key, once the server holds it', () => {
  expect(thumbSrc(drawn(hero), hero)?.src).toBe(`${URL}sample/_draft/a%2Fb/#sill-sample`);
  expect(thumbSrc(null, hero)).toBeNull();
  expect(thumbSrc(drawn(hero), { ...hero, _key: 'other' })).toBeNull();
  expect(thumbSrc(drawn(hero), { _type: 'sectionHero' })).toBeNull();
});

test('only a collapsed section the server draws differently needs a new draft', () => {
  expect(thumbsStale(null, input([hero]))).toBe(false);
  expect(thumbsStale(null, input([{ ...hero, collapsed: true }]))).toBe(true);
  expect(thumbsStale(drawn(hero), input([{ ...hero, collapsed: true }]))).toBe(false);
  expect(thumbsStale(drawn(hero), input([{ ...hero, heading: 'New', collapsed: true }]))).toBe(true);
});

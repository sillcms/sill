/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { EntryInput } from '../entries';
import { swapKey } from './sectionSwap';

const hero = (heading: string, settings: object = {}) => ({ _type: 'sectionHero', _key: 'hero', heading, settings });
const cta = (heading = 'Start') => ({ _type: 'sectionCta', _key: 'cta', heading });
const text = (t: string) => ({ _type: 'block', _key: 'p1', children: [{ _type: 'span', text: t }] });
const page = (body: NonNullable<EntryInput['body']>, title = 'About'): EntryInput => ({ type: 'page', slug: 'about', lang: 'en', title, body });

test('a change inside one section names that section', () => {
  expect(swapKey(page([hero('Hi'), cta()]), page([hero('Hello'), cta()]))).toBe('hero');
  expect(swapKey(page([text('a'), hero('Hi'), cta()]), page([text('a'), hero('Hi'), cta('Go')]))).toBe('cta');
});

test('a change that reaches past one section reloads', () => {
  const before = page([hero('Hi'), cta()]);
  // reorder, add, delete
  expect(swapKey(before, page([cta(), hero('Hi')]))).toBeNull();
  expect(swapKey(before, page([hero('Hi'), cta(), { ...cta(), _key: 'cta2' }]))).toBeNull();
  expect(swapKey(before, page([hero('Hi')]))).toBeNull();
  // two sections, another field, text outside sections, shown or hidden on the site
  expect(swapKey(before, page([hero('Hello'), cta('Go')]))).toBeNull();
  expect(swapKey(before, page([hero('Hello'), cta()], 'New title'))).toBeNull();
  expect(swapKey(page([text('a'), cta()]), page([text('b'), cta()]))).toBeNull();
  expect(swapKey(before, page([hero('Hi', { hidden: true }), cta()]))).toBeNull();
  expect(swapKey(page([hero('Hi', { hidden: true }), cta()]), page([hero('Hello', { hidden: true }), cta()]))).toBeNull();
  // nothing changed
  expect(swapKey(before, page([hero('Hi'), cta()]))).toBeNull();
});

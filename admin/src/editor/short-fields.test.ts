/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { readShortField, writeShortField } from './short-fields';

const img = (alt: string) => ({ src: '/media/a.png', alt, width: 4, height: 3 });
const hero = { _type: 'sectionHero', _key: 'h', heading: 'H', image: img('Old'), buttons: [{ text: 'A', href: '/a' }, { text: 'B', href: '/b' }] };

test('reads a button and an image by the path the page marks', () => {
  expect(readShortField(hero, 'buttons.1.text')).toEqual({ kind: 'button', text: 'B', href: '/b' });
  expect(readShortField(hero, 'image.alt')).toEqual({ kind: 'image', src: '/media/a.png', alt: 'Old' });
  expect(readShortField({ _type: 'sectionCta', button: { text: 'Go', href: '/go' } }, 'button.text')).toEqual({ kind: 'button', text: 'Go', href: '/go' });
  expect(readShortField({ _type: 'sectionQuote', photo: img('P') }, 'photo.alt')).toMatchObject({ alt: 'P' });
  expect(readShortField({ _type: 'sectionLogos', logos: [img('L')] }, 'logos.0.alt')).toMatchObject({ alt: 'L' });
  expect(readShortField({ _type: 'sectionCards', cards: [{ title: 'T', image: img('C') }] }, 'cards.0.image.alt')).toMatchObject({ alt: 'C' });
});

test('an unknown or missing field, a long field or a decorative image gives nothing and writes nothing', () => {
  for (const field of ['buttons.2.text', 'button.text', 'photo.alt', 'heading', 'constructor.alt', 'nope']) {
    expect(readShortField(hero, field)).toBeNull();
    expect(writeShortField(hero, field, { text: 'x' })).toBeNull();
  }
  expect(readShortField({ _type: 'sectionHero' }, 'image.alt')).toBeNull();
  expect(readShortField({ _type: 'sectionHero', image: { ...img(''), decorative: true } }, 'image.alt')).toBeNull();
  expect(readShortField({ _type: 'sectionNope', button: { text: 'Go', href: '/' } }, 'button.text')).toBeNull();
});

test('a write replaces only that object and keeps its other keys', () => {
  const next = writeShortField(hero, 'buttons.1.text', { text: 'New', href: '/new' });
  expect(next).toEqual({ ...hero, buttons: [{ text: 'A', href: '/a' }, { text: 'New', href: '/new' }] });
  const card = { _type: 'sectionCards', cards: [{ title: 'T', href: '/t', image: { ...img('C'), version: 'v1' } }, { title: 'U' }] };
  expect(writeShortField(card, 'cards.0.image.alt', { alt: '' })).toEqual({ ...card, cards: [{ title: 'T', href: '/t', image: { ...img(''), version: 'v1' } }, { title: 'U' }] });
});

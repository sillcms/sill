/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { frameOrigin, frameSrc, knownField, newToken, parseFrameMessage, selectMessage } from './liveEditProtocol';

const frame = {};
const TOKEN = '0123456789abcdef0123456789abcdef';
const expected = { origin: 'https://site.example', source: frame, token: TOKEN };
const parse = (data: unknown, from: { origin?: string; source?: unknown } = {}) =>
  parseFrameMessage({ origin: from.origin ?? expected.origin, source: from.source ?? frame, data }, expected);
const msg = (rest: Record<string, unknown>) => ({ sill: 'live-edit', v: 1, token: TOKEN, ...rest });

describe('parseFrameMessage', () => {
  test('accepts ready, select and action from the frame', () => {
    expect(parse(msg({ type: 'ready' }))).toEqual({ type: 'ready' });
    expect(parse(msg({ type: 'select', key: 'hero', field: 'cards.1.title' }))).toEqual({ type: 'select', key: 'hero', field: 'cards.1.title' });
    expect(parse(msg({ type: 'select', key: null }))).toEqual({ type: 'select', key: null });
    expect(parse(msg({ type: 'action', action: 'add-after', key: 'hero' }))).toEqual({ type: 'action', action: 'add-after', key: 'hero' });
  });

  test('a select may say where its field sits; a malformed rect drops the message', () => {
    const rect = { x: 10, y: -4.5, width: 120, height: 40 };
    const select = { type: 'select', key: 'hero', field: 'image.alt' };
    expect(parse(msg({ ...select, rect: { ...rect, extra: 1 } }))).toEqual({ type: 'select', key: 'hero', field: 'image.alt', rect });
    for (const bad of [null, 'x', [], { ...rect, x: '10' }, { ...rect, y: Number.NaN }, { ...rect, width: -1 }, { x: 1, y: 1 }]) expect(parse(msg({ ...select, rect: bad }))).toBeNull();
  });

  test('takes a click id only as 32 hex digits', () => {
    const select = { type: 'select' as const, key: 'hero', field: 'heading', session: 'a'.repeat(32) };
    expect(parse(msg(select))).toEqual(select);
    for (const session of [null, 1, '', 'A'.repeat(32)]) expect(parse(msg({ ...select, session }))).toBeNull();
  });

  test('accepts typed text and its end only with a section, a field path and plain text', () => {
    const session = 'a'.repeat(32);
    const input = { type: 'input' as const, key: 'hero', field: 'heading', text: '<b>x</b>', session, n: 1, seen: 0 };
    const end = { type: 'edit-end' as const, key: 'hero', field: 'heading', session };
    expect(parse(msg({ ...input, html: '<b>' }))).toEqual(input);
    expect(parse(msg(end))).toEqual(end);
    for (const session of [undefined, null, 1, '', 'a'.repeat(33)]) {
      expect(parse(msg({ ...input, session }))).toBeNull();
      expect(parse(msg({ ...end, session }))).toBeNull();
    }
    for (const n of [undefined, '1', 0, -1, 1.5, Number.NaN]) expect(parse(msg({ ...input, n }))).toBeNull();
    for (const seen of [undefined, '0', -1, 0.5, 1]) expect(parse(msg({ ...input, seen }))).toBeNull();
    for (const bad of [{ text: 1 }, { text: undefined }, { key: null }, { field: undefined }, { field: '__proto__' }, { token: 'f'.repeat(32) }]) expect(parse(msg({ ...input, ...bad }))).toBeNull();
  });

  test('accepts a history step only as undo or redo', () => {
    expect(parse(msg({ type: 'history', step: 'undo' }))).toEqual({ type: 'history', step: 'undo' });
    expect(parse(msg({ type: 'history', step: 'redo' }))).toEqual({ type: 'history', step: 'redo' });
    const from = { session: 'a'.repeat(32), n: 2, seen: 1, text: 'x' };
    expect(parse(msg({ type: 'history', step: 'undo', from: { ...from, html: '<b>' } }))).toEqual({ type: 'history', step: 'undo', from });
    for (const bad of [null, 'x', { ...from, session: 'x' }, { ...from, n: 0 }, { ...from, seen: 2 }, { ...from, text: 1 }]) expect(parse(msg({ type: 'history', step: 'undo', from: bad }))).toBeNull();
    for (const step of [undefined, null, 'toString', 1]) expect(parse(msg({ type: 'history', step }))).toBeNull();
  });

  test('ignores a message from another origin or window', () => {
    expect(parse(msg({ type: 'ready' }), { origin: 'https://evil.example' })).toBeNull();
    expect(parse(msg({ type: 'ready' }), { source: {} })).toBeNull();
    expect(parseFrameMessage({ origin: expected.origin, source: null, data: msg({ type: 'ready' }) }, { ...expected, source: null })).toBeNull();
  });

  test('ignores a message without the current token', () => {
    const { token: _, ...bare } = msg({ type: 'ready' });
    expect(parse(bare)).toBeNull();
    expect(parse(msg({ type: 'ready', token: 'f'.repeat(32) }))).toBeNull();
    expect(parse(msg({ type: 'ready', token: TOKEN.toUpperCase() }))).toBeNull();
    expect(parseFrameMessage({ origin: expected.origin, source: frame, data: msg({ type: 'ready' }) }, { ...expected, token: null })).toBeNull();
    expect(parseFrameMessage({ origin: expected.origin, source: frame, data: msg({ type: 'ready', token: null }) }, { ...expected, token: null })).toBeNull();
  });

  test('accepts a reload acknowledgement and a leaving notice only with the token', () => {
    expect(parse(msg({ type: 'reload-ack' }))).toEqual({ type: 'reload-ack' });
    expect(parse(msg({ type: 'leaving' }))).toEqual({ type: 'leaving' });
    const { token: _, ...bare } = msg({ type: 'reload-ack' });
    expect(parse(bare)).toBeNull();
    expect(parse({ ...bare, token: 'f'.repeat(32) })).toBeNull();
  });

  test('ignores an unknown protocol, version, type or shape', () => {
    expect(parse(msg({ type: 'ready', v: 2 }))).toBeNull();
    expect(parse({ sill: 'other', v: 1, type: 'ready' })).toBeNull();
    expect(parse(msg({ type: 'reload' }))).toBeNull();
    expect(parse(msg({ type: 'action', action: 'publish', key: 'hero' }))).toBeNull();
    expect(parse(msg({ type: 'action', action: 'show', key: 'hero' }))).toBeNull();
    expect(parse(msg({ type: 'action', action: 'up' }))).toBeNull();
    expect(parse(msg({ type: 'select', key: '' }))).toBeNull();
    expect(parse(msg({ type: 'select', key: 'hero', field: '__proto__.x' }))).toBeNull();
    expect(parse(msg({ type: 'select', key: 'hero', field: 7 }))).toBeNull();
    expect(parse('sill:live-preview:ack')).toBeNull();
  });
});

test('knownField accepts only fields the section type has', () => {
  expect(knownField('sectionCards', 'cards.0.title')).toBe(true);
  expect(knownField('sectionCards', 'heading')).toBe(true);
  expect(knownField('sectionCards', 'quote')).toBe(false);
  for (const field of ['intro', 'buttons.1.text', 'cards.0.badge', 'cards.0.linkLabel']) expect(knownField('sectionCards', field)).toBe(true);
  for (const field of ['intro', 'buttons.0.text', 'items.0.badge']) expect(knownField('sectionFaq', field)).toBe(true);
  expect(knownField('sectionHero', 'cards.0.title')).toBe(false);
  expect(knownField('sectionMystery', 'heading')).toBe(false);
});

test('a sandboxed frame without allow-same-origin sends from origin "null"', () => {
  expect(frameOrigin('https://site.example/preview/lp_x/', 'allow-scripts allow-same-origin')).toBe('https://site.example');
  expect(frameOrigin('http://localhost:5173/preview/lp_x/', 'allow-scripts')).toBe('null');
});

test('the frame address carries the admin origin and the token in its hash', () => {
  expect(frameSrc('https://site.example/preview/lp_x/#old', 'http://localhost:5173', TOKEN)).toBe(
    `https://site.example/preview/lp_x/#sill-admin=http%3A%2F%2Flocalhost%3A5173&sill-token=${TOKEN}`,
  );
  expect(selectMessage('hero', true)).toEqual({ sill: 'live-edit', v: 1, type: 'select', key: 'hero', edit: true });
});

test('a token is 128 random bits as hex, new each time', () => {
  const a = newToken();
  expect(a).toMatch(/^[0-9a-f]{32}$/);
  expect(newToken()).not.toBe(a);
});

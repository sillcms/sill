/// <reference types="bun" />
import { expect, test } from 'bun:test';
import type { MediaUse } from './media';
import {
  focalFromKey,
  focalFromPointer,
  focalOf,
  focalText,
  formatBytes,
  libraryTotals,
  objectPosition,
  tileMeta,
  uploadProgress,
  usageSummary,
  usedInLabel,
  deleteWarning,
  knownUsage,
} from './media-library';

test('formatBytes reads like a file manager', () => {
  expect(formatBytes(512)).toBe('512 B');
  expect(formatBytes(1536)).toBe('1.5 KB');
  expect(formatBytes(2 * 1024 * 1024)).toBe('2 MB');
  expect(formatBytes(212 * 1024 * 1024)).toBe('212 MB');
});

test('tileMeta names the type, size and dimensions', () => {
  expect(tileMeta({ mime: 'image/jpeg', size: 245_760, width: 1600, height: 900 })).toBe('JPG · 240 KB · 1600 × 900');
  expect(tileMeta({ mime: 'application/pdf', size: 2048, width: null, height: null })).toBe('PDF · 2 KB');
});

test('an unset focal point is the centre', () => {
  expect(focalOf({ focal_x: null, focal_y: null })).toEqual({ x: 0.5, y: 0.5 });
  expect(objectPosition({ focal_x: null, focal_y: null })).toBe('50% 50%');
  expect(objectPosition({ focal_x: 0.25, focal_y: 0.8 })).toBe('25% 80%');
});

test('a click on the preview sets the focal point inside the image', () => {
  const box = { left: 100, top: 50, width: 400, height: 200 };
  expect(focalFromPointer(box, 200, 100)).toEqual({ x: 0.25, y: 0.25 });
  expect(focalFromPointer(box, 0, 999)).toEqual({ x: 0, y: 1 });
  expect(focalFromPointer({ left: 0, top: 0, width: 0, height: 0 }, 5, 5)).toEqual({ x: 0.5, y: 0.5 });
});

test('arrow keys move the focal point and stop at the edges', () => {
  expect(focalFromKey({ x: 0.5, y: 0.5 }, 'ArrowRight')).toEqual({ x: 0.55, y: 0.5 });
  expect(focalFromKey({ x: 0.5, y: 0.5 }, 'ArrowUp', true)).toEqual({ x: 0.5, y: 0.49 });
  expect(focalFromKey({ x: 0, y: 1 }, 'ArrowLeft')).toEqual({ x: 0, y: 1 });
  expect(focalFromKey({ x: 0.5, y: 0.5 }, 'Enter')).toBeNull();
  expect(focalText({ x: 0.5, y: 0.5 })).toBe('Centre');
  expect(focalText({ x: 0.42, y: 0.3 })).toBe('42% across, 30% down');
});

test('upload progress counts failed files as finished', () => {
  expect(
    uploadProgress([
      { name: 'a', status: 'done' },
      { name: 'b', status: 'failed', error: 'too large' },
      { name: 'c', status: 'uploading' },
      { name: 'd', status: 'waiting' },
    ]),
  ).toEqual({ done: 1, failed: 1, total: 4, percent: 50 });
  expect(uploadProgress([]).percent).toBe(0);
});

test('summaries count in words', () => {
  expect(usageSummary(0)).toBe('Not used in any entry');
  expect(usageSummary(1)).toBe('Used in 1 place');
  expect(usageSummary(3)).toBe('Used in 3 places');
  expect(usedInLabel(0)).toBe('Not used');
  expect(usedInLabel(1)).toBe('Used in 1 place');
  expect(usedInLabel(2)).toBe('Used in 2 places');
  expect(libraryTotals(1, 2048)).toBe('1 file · 2 KB');
  expect(libraryTotals(48, 212 * 1024 * 1024)).toBe('48 files · 212 MB');
});

test('the delete warning never calls unknown usage unused', () => {
  const use = (status: MediaUse['status']): MediaUse => ({
    entry_id: 'e',
    title: 'T',
    type: 'post',
    lang: 'en',
    status,
    slot: 'cover',
    updated_at: '2026-12-01T00:00:00Z',
  });
  expect(deleteWarning(undefined)).toContain("Couldn't check");
  expect(deleteWarning(undefined)).not.toContain('No entry uses');
  expect(deleteWarning({ data: [], hidden: 0, themes: [], settings: [] })).toBe('No entry uses this file. This cannot be undone.');
  expect(deleteWarning({ data: [], hidden: 2, themes: [], settings: [] })).toBe(
    "Used in 2 places, 2 of them in entries you can't open. Those entries will show a broken image.",
  );
  expect(deleteWarning({ data: [use('published'), use('draft')], hidden: 0, themes: [], settings: [] })).toBe(
    'Used in 2 places, 1 of them published. Those entries will show a broken image.',
  );
  const logo = [{ theme: 'Business', option: 'Logo' }];
  expect(deleteWarning({ data: [], hidden: 0, themes: logo, settings: [] })).toBe(
    'The theme Business uses it (Logo). The site will show without it. This cannot be undone.',
  );
  expect(deleteWarning({ data: [use('draft')], hidden: 0, themes: logo, settings: [] })).toBe(
    'Used in 1 place. Those entries will show a broken image. The theme Business uses it (Logo).',
  );
  expect(deleteWarning({ data: [], hidden: 0, themes: [], settings: ['Site icon'] })).toBe(
    'Settings use it (Site icon). The site will show without it. This cannot be undone.',
  );
});

test('cached usage is unknown while it refetches (#283 review)', () => {
  const cached = { data: [], hidden: 0, themes: [], settings: [] };
  expect(knownUsage({ data: cached, isFetching: true, isError: false })).toBeUndefined();
  expect(deleteWarning(knownUsage({ data: cached, isFetching: true, isError: false }))).not.toContain('No entry uses');
  expect(knownUsage({ data: cached, isFetching: false, isError: true })).toBeUndefined();
  expect(knownUsage({ data: cached, isFetching: false, isError: false })).toBe(cached);
});

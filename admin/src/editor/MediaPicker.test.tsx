/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import type { MediaFolder } from '../media';
import { FolderNav } from './MediaPicker';
import { focusCurrentCrumb } from './picker-focus';

const folder: MediaFolder = {
  id: 'f2',
  name: 'Team',
  parent_id: 'f1',
  file_count: 0,
  folder_count: 0,
  created_at: '2026-12-11T10:00:00Z',
  updated_at: '2026-12-11T10:00:00Z',
};

const render = (folders: Parameters<typeof FolderNav>[0]['folders']) =>
  renderToStaticMarkup(<FolderNav path={[{ id: 'f1', name: 'Photos' }]} folders={folders} onOpen={() => {}} />);

test('opening a folder puts focus on its crumb, the one marked as the current location', () => {
  let asked = '';
  let focused = false;
  focusCurrentCrumb({
    querySelector: ((selector: string) => {
      asked = selector;
      return { focus: () => (focused = true) };
    }) as ParentNode['querySelector'],
  });
  expect(asked).toBe('[aria-current="location"]');
  expect(focused).toBe(true);
  expect(render({ isPending: false, isError: false, data: { data: [], total: 0 } })).toContain(
    '<button type="button" aria-current="location">Photos</button>',
  );
});

test('a folder list still loading says so instead of looking empty', () => {
  expect(render({ isPending: true, isError: false })).toContain('<p class="ed-muted" aria-hidden="true">Loading folders…</p>');
});

test('the status region first paints empty, so the loading text arrives as a change screen readers announce', () => {
  expect(render({ isPending: true, isError: false })).toContain('<p role="status" class="visually-hidden"></p>');
});

test('the status region stays in place once folders load, so screen readers announce the next change', () => {
  expect(render({ isPending: false, isError: false, data: { data: [], total: 0 } })).toContain(
    '<p role="status" class="visually-hidden"></p>',
  );
});

test('a folder list that failed to load is announced as an alert', () => {
  const html = render({ isPending: false, isError: true });
  expect(html).toContain('<p role="alert" class="ed-muted">Could not load folders.</p>');
  expect(html).not.toContain('ed-picker-folders');
});

test('a loaded folder lists its subfolders', () => {
  const html = render({ isPending: false, isError: false, data: { data: [folder], total: 1 } });
  expect(html).toContain('aria-label="Folders in Photos"');
  expect(html).toContain('>Team</button>');
  expect(html).not.toContain('Loading folders');
});

test('a media tile sizes to its image and file name instead of the plain button height', async () => {
  const css = await Bun.file(new URL('./editor.css', import.meta.url)).text();
  const at = css.indexOf('.ed-media-item {');
  expect(at).toBeGreaterThanOrEqual(0);
  const rule = css.slice(at, css.indexOf('}', at));
  expect(rule).toContain('height: auto;');
});

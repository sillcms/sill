/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { BodyEditor } from './BodyEditor';
import { sampleSrc } from './SectionPicker';
import { sectionStylesQuery } from './section-styles';
import { SECTION_TYPES, sectionType, setSectionKeySource } from './sections';

// The section picker draws each type and theme style from the preview's
// sample route, and the cards carry the selection visual mode shows.

const noop = () => {};
const PREVIEW = 'http://site.test/preview/lp_abc/';
const themeStyles: Record<string, { key: string; label: string; description: string }[]> = {
  sectionHero: [{ key: 'split', label: 'Split', description: '' }],
  sectionCta: [{ key: 'band', label: 'Band', description: '' }],
};
const styles = { theme: 'business', styles: themeStyles };

const section = (type: string, key: string): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), settings: { anchorId: `${t.anchor}-${key}` } };
};

let next = 0;
beforeEach(() => {
  next = 0;
  setSectionKeySource(() => `k${++next}`);
});
const cleanups: (() => Promise<void>)[] = [];
afterEach(async () => {
  for (const c of cleanups.splice(0)) await c();
});
const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
async function click(el: HTMLElement) {
  await act(async () => el.click());
  await settle();
}

async function mount(body: PTObject[], previewUrl: string | null = PREVIEW) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const changes: PTObject[][] = [];
  const selections: string[] = [];
  let select: (key: string | null) => void = noop;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sectionStylesQuery.queryKey, styles);
  function Harness() {
    const [selected, setSelected] = useState<string | null>(null);
    select = setSelected;
    return (
      <BodyEditor
        initial={body}
        language={{ code: 'en', direction: 'ltr' }}
        defaultLanguage={{ code: 'en', direction: 'ltr' }}
        onChange={(b) => changes.push(b)}
        labelledBy="l"
        marks={[]}
        activeMark={null}
        onComment={noop}
        onMarkSelect={noop}
        selected={selected}
        onSelect={(key) => {
          selections.push(key);
          setSelected(key);
        }}
        previewUrl={previewUrl}
      />
    );
  }
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <Harness />
      </QueryClientProvider>,
    ),
  );
  await settle();
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  return { host, changes, selections, select: (key: string | null) => act(async () => select(key)) };
}

const openPicker = async (host: HTMLElement) => {
  const add = host.querySelector<HTMLElement>('.sec-add');
  if (!add) throw new Error('no Add section');
  await click(add);
};
const choices = () => [...document.querySelectorAll<HTMLElement>('.sec-pick-choice')];

test('the picker shows every section type and every theme style, each drawn from the sample route', async () => {
  const { host } = await mount([]);
  await openPicker(host);
  const shown = choices().map((li) => [li.querySelector('.global-pick-item')?.firstElementChild?.textContent, li.querySelector('.global-pick-item')?.getAttribute('data-style'), li.querySelector('iframe')?.getAttribute('src')]);
  const want = SECTION_TYPES.flatMap((t) => ['_default', ...(themeStyles[t.type] ?? []).map((s) => s.key)].map((style) => [t.label, style, sampleSrc(PREVIEW, t.type, style)]));
  expect(shown).toEqual(want);
  expect(want).toContainEqual(['Hero', 'split', 'http://site.test/preview/lp_abc/sample/sectionHero/split/#sill-sample']);
  expect(choices().every((li) => li.querySelector('iframe')?.getAttribute('sandbox') === 'allow-same-origin')).toBe(true);
});

test('without a live preview the picker lists names and no frames', async () => {
  const { host } = await mount([], null);
  await openPicker(host);
  expect(choices().length).toBe(SECTION_TYPES.length + 2);
  expect(document.querySelector('.sec-pick iframe')).toBeNull();
});

test('picking a theme style adds the section with that style', async () => {
  const { host, changes } = await mount([section('sectionCta', 'cta')]);
  await openPicker(host);
  const split = document.querySelector<HTMLElement>('.global-pick-item[data-style="split"]');
  if (!split) throw new Error('no Split');
  await click(split);
  const added = changes.at(-1)?.find((b) => b._type === 'sectionHero');
  expect(added?.settings).toEqual({ anchorId: 'hero', style: 'split' });
});

test('the selected card is marked, and focus in a card selects its section', async () => {
  const { host, selections, select } = await mount([section('sectionHero', 'hero'), section('sectionCta', 'cta')]);
  await select('cta');
  const marked = () => [...host.querySelectorAll<HTMLElement>('.sec-host')].map((h) => h.hasAttribute('data-selected'));
  expect(marked()).toEqual([false, true]);
  const heroField = host.querySelectorAll<HTMLElement>('.sec-host')[0]?.querySelector<HTMLElement>('.sec-handle, .sec-head');
  if (!heroField) throw new Error('no hero handle');
  await act(async () => heroField.focus());
  expect(selections.at(-1)).toBe('hero');
  expect(marked()).toEqual([true, false]);
});

test('a section added while only the selected card shows is selected, then focused', async () => {
  const { host, selections, select } = await mount([section('sectionHero', 'hero')]);
  await select('hero');
  // Visual mode's rule: cards other than the selected one are not displayed.
  const style = document.createElement('style');
  style.textContent = '.sec-host:not([data-selected]) { display: none; }';
  document.head.append(style);
  try {
    await openPicker(host);
    const quote = [...document.querySelectorAll<HTMLElement>('.global-pick-item')].find((el) => el.firstElementChild?.textContent === 'Quote');
    if (!quote) throw new Error('no Quote');
    await click(quote);
    await settle();
    expect(selections.at(-1)).toBe('k1');
    const added = [...host.querySelectorAll<HTMLElement>('.sec-host')][1];
    expect(added?.hasAttribute('data-selected')).toBe(true);
    expect(added?.contains(document.activeElement)).toBe(true);
  } finally {
    style.remove();
  }
});

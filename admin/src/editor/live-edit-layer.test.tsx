/// <reference types="bun" />
import '../test-dom';
import { afterAll, afterEach, beforeEach, expect, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, createRef } from 'react';
import { createRoot } from 'react-dom/client';
import type { PTObject } from '../pt/convert';
import { toastManager } from '../toast';
import { BodyEditor, type BodyEditorHandle } from './BodyEditor';
import type { LiveEditCommand } from './SectionEditor';
import { sectionStylesQuery } from './section-styles';
import { sectionType, setSectionKeySource } from './sections';

// The live preview's section menu runs through the same section layer as the
// card buttons: each action must leave the same saved body.

const noop = () => {};
const realAdd = toastManager.add;
toastManager.add = (opts) => opts.id ?? '';
afterAll(() => {
  toastManager.add = realAdd;
});

const section = (type: string, key: string): PTObject => {
  const t = sectionType(type);
  if (!t) throw new Error(type);
  return { _type: type, _key: key, ...t.starter(), settings: { anchorId: `${t.anchor}-${key}` } };
};
const page = () => [section('sectionHero', 'hero'), { ...section('sectionCards', 'cards'), heading: 'Why Sill' }, section('sectionCta', 'cta')];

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

async function mount(body: PTObject[], editable = true) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const changes: PTObject[][] = [];
  const ref = createRef<BodyEditorHandle>();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sectionStylesQuery.queryKey, { theme: 'starter', styles: {} });
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
      <BodyEditor
        ref={ref}
        initial={body}
        language={{ code: 'en', direction: 'ltr' }}
        defaultLanguage={{ code: 'en', direction: 'ltr' }}
        onChange={(b) => changes.push(b)}
        labelledBy="l"
        marks={[]}
        activeMark={null}
        onComment={noop}
        onMarkSelect={noop}
        editable={editable}
      />
      </QueryClientProvider>,
    ),
  );
  await settle();
  cleanups.push(async () => {
    await act(async () => root.unmount());
    host.remove();
  });
  const run = async (command: LiveEditCommand) => {
    let result = false;
    await act(async () => {
      result = ref.current?.liveEdit(command) ?? false;
    });
    await settle();
    return result;
  };
  return { host, changes, run, last: () => changes.at(-1) };
}

const button = (root: ParentNode, label: string) => {
  const b = [...root.querySelectorAll<HTMLElement>('button, [role="switch"]')].find((el) => el.getAttribute('aria-label') === label || el.textContent?.trim() === label);
  if (!b) throw new Error(`no button ${label}`);
  return b;
};
// The label that names a switch; a click on it toggles the switch.
const toggle = (root: ParentNode, label: string) => {
  const el = [...root.querySelectorAll<HTMLElement>('label')].find((l) => l.textContent?.trim() === label && l.querySelector('[role="switch"]'));
  if (!el) throw new Error(`no switch ${label}`);
  return el;
};
const pick = (label: string) => {
  const b = [...document.querySelectorAll<HTMLElement>('.global-pick-item')].find((el) => el.firstElementChild?.textContent === label);
  if (!b) throw new Error(`no section type ${label}`);
  return b;
};
async function click(el: HTMLElement) {
  await act(async () => el.click());
  await settle();
}
const card = (host: HTMLElement, index: number) => {
  const el = host.querySelectorAll<HTMLElement>('.sec-card')[index];
  if (!el) throw new Error(`no card ${index}`);
  return el;
};

// Runs the form's way and the page's way on fresh editors with the same keys, and compares the saved bodies.
async function same(form: (host: HTMLElement) => Promise<void>, command: LiveEditCommand, confirm = false) {
  const a = await mount(page());
  await form(a.host);
  if (confirm) await click(button(document.body, 'Delete section'));
  expect(a.changes.length).toBeGreaterThan(0);
  const formBody = a.last();
  for (const c of cleanups.splice(0)) await c();
  next = 0;
  const b = await mount(page());
  expect(await b.run(command)).toBe(true);
  if (confirm) await click(button(document.body, 'Delete section'));
  expect(formBody).toBeDefined();
  expect(b.last()).toEqual(formBody);
}

test('move up from the page gives the same body as the card button', async () => {
  await same((host) => click(button(host, 'Move Cards up')), { type: 'action', action: 'up', key: 'cards' });
});

test('move down from the page gives the same body as the card button', async () => {
  await same((host) => click(button(host, 'Move Cards down')), { type: 'action', action: 'down', key: 'cards' });
});

test('duplicate from the page gives the same body as the card button', async () => {
  await same((host) => click(button(host, 'Duplicate Cards')), { type: 'action', action: 'duplicate', key: 'cards' });
});

test('delete from the page asks the same question and gives the same body', async () => {
  await same((host) => click(button(host, 'Delete Cards')), { type: 'action', action: 'delete', key: 'cards' }, true);
});

test('hide from the page gives the same body as the Hide on site switch', async () => {
  await same(async (host) => {
    await click(button(host, 'Cards settings'));
    await click(toggle(card(host, 1), 'Hide on site'));
  }, { type: 'action', action: 'hide', key: 'cards' });
});

test('Add section after a section inserts the picked type at that position', async () => {
  const { run, last } = await mount(page());
  expect(await run({ type: 'action', action: 'add-after', key: 'hero' })).toBe(true);
  await click(pick('Quote'));
  expect(last()?.map((b) => b._type)).toEqual(['sectionHero', 'sectionQuote', 'sectionCards', 'sectionCta']);
});

test('Add section before the first section inserts at the top', async () => {
  const { run, last } = await mount(page());
  expect(await run({ type: 'action', action: 'add-before', key: 'hero' })).toBe(true);
  await click(pick('FAQ'));
  expect(last()?.[0]?._type).toBe('sectionFaq');
});

test("clicking a card title on the page focuses that card's title field", async () => {
  const { host, run } = await mount(page());
  expect(await run({ type: 'select', key: 'cards', field: 'cards.1.title' })).toBe(true);
  const focused = document.activeElement;
  expect(focused instanceof HTMLInputElement && focused.dataset.field === 'cards.1.title').toBe(true);
  expect(card(host, 1).contains(focused)).toBe(true);
});

test('an unknown section key changes nothing', async () => {
  const { run, changes } = await mount(page());
  const before = document.activeElement;
  expect(await run({ type: 'select', key: 'nope' })).toBe(false);
  expect(await run({ type: 'action', action: 'delete', key: 'nope' })).toBe(false);
  expect(await run({ type: 'action', action: 'up', key: 'hero' })).toBe(false);
  expect(changes).toEqual([]);
  expect(document.activeElement).toBe(before);
});

test('a field the section lacks changes nothing: no focus move, no selection, no change to the body', async () => {
  const { run, changes } = await mount(page());
  const before = document.activeElement;
  expect(await run({ type: 'select', key: 'cards', field: 'quote' })).toBe(false);
  expect(await run({ type: 'select', key: 'cards', field: 'cards.9.title' })).toBe(false);
  expect(document.activeElement).toBe(before);
  expect(changes).toEqual([]);
});

test('a reader without edit rights cannot change the body from the page', async () => {
  const { run, changes } = await mount(page(), false);
  expect(await run({ type: 'action', action: 'duplicate', key: 'cards' })).toBe(false);
  expect(changes).toEqual([]);
});

/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, expect, test } from 'bun:test';
import { zodResolver } from '@hookform/resolvers/zod';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { FormProvider, useForm } from 'react-hook-form';
import { z } from 'zod';
import { type Profile, sessionQuery } from '../api';
import { type ContentField, contentModelQuery } from '../content-model';
import { type Entry, linkedEntryQuery } from '../entries';
import { chosenMediaQuery, mediaKeys } from '../media';
import { siteQuery } from '../nav';
import { profileFor } from '../test-capabilities';
import { EVENT_FIELDS, EVENT_MODEL, field } from '../test-content-model';
import { CustomFields } from './CustomFields';
import { changedFields, type FieldValues, fieldsSchema, fieldValues } from './custom-fields';

const realFetch = globalThis.fetch;
// A short name as the id of an entry.
const uid = (name: string) => `00000000-0000-4000-8000-${Buffer.from(name).toString('hex').padStart(12, '0')}`;
const person = (name: string, title: string, over = {}) => ({ id: uid(name), type: 'person', title, slug: name, lang: 'en', status: 'draft', ...over });
const PEOPLE = [person('p1', 'Ada'), person('p2', 'Grace', { lang: 'de', status: 'published' }), person('p3', 'Linus'), person('zed', 'Zed'), person('old', 'Old friend')];
const image = (id: string) => ({ id, filename: `${id}.png`, mime: 'image/png', url: `/${id}.png` });
// A list as the server pages it: from an offset, or after the item a cursor names.
function pageOf(list: { id: string }[], asked: URLSearchParams) {
  const cursor = asked.get('cursor');
  const from = cursor ? list.findIndex((one) => one.id === cursor) + 1 : Number(asked.get('offset'));
  const data = list.slice(from, from + Number(asked.get('limit')));
  const remaining = list.length - from - data.length;
  return Response.json({ data, total: list.length, ...(remaining > 0 && { next_cursor: data.at(-1)?.id, remaining }) });
}
let requested: string[] = [];
beforeEach(() => {
  requested = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      const url = new URL(String(input), 'http://localhost');
      requested.push(`${url.pathname}${url.search}`);
      // The first page of many people: the others are found by searching.
      if (url.pathname.endsWith('/entries')) {
        const term = url.searchParams.get('q')?.toLowerCase();
        const found = PEOPLE.filter((p) => p.title.toLowerCase().includes(term ?? ''));
        return Response.json(term ? { data: found, total: found.length } : { data: PEOPLE.slice(0, 3), total: 1000, next_cursor: 'c', remaining: 997 });
      }
      if (url.pathname.endsWith('/entries/links')) {
        const ids = url.searchParams.get('ids')?.split(',') ?? [];
        if (ids.includes(uid('deny'))) return Response.json({ detail: 'forbidden' }, { status: 403 });
        if (ids.includes(uid('down'))) return Response.json({ detail: 'down' }, { status: 500 });
        const links = ids.flatMap((id) => (id === uid('gone') ? [] : [[id, id === uid('shut') ? { restricted: true } : (PEOPLE.find((p) => p.id === id) ?? person('', 'Lee'))]]));
        return Response.json({ data: Object.fromEntries(links) });
      }
      if (/\/media\/[^/]+$/.test(url.pathname)) {
        const file = /\/media\/(m\d)$/.exec(url.pathname)?.[1];
        if (!file) return Response.json({ detail: 'invalid id' }, { status: 400 });
        if (file === 'm0') return Response.json({ detail: 'not found' }, { status: 404 });
      }
      const file = /\/media\/(m\d)$/.exec(url.pathname)?.[1];
      if (file === 'm7') return Response.json({ detail: 'forbidden' }, { status: 403 });
      if (file === 'm9') return Response.json({ data: { id: file, filename: 'handout.pdf', mime: 'application/pdf', url: '/handout.pdf' } });
      if (file) return Response.json({ data: image(file) });
      if (url.pathname.endsWith('/media')) {
        const pdf = { id: 'm8', filename: 'menu.pdf', mime: 'application/pdf', url: '/menu.pdf' };
        return Response.json({ data: [url.searchParams.get('mime') === 'application/pdf' ? pdf : image('m2')], total: 1 });
      }
      return Response.json({ data: [], total: 0 });
    },
    { preconnect: realFetch.preconnect },
  );
});
afterEach(() => {
  globalThis.fetch = realFetch;
  document.body.innerHTML = '';
});

const settle = () => act(async () => new Promise((resolve) => setTimeout(resolve, 20)));

type Stored = NonNullable<Entry['fields']>;

// The rows in a form of their own, with what a save would send.
type Options = { fields?: ContentField[]; readOnly?: boolean; role?: Profile['role']; siteLoaded?: boolean; seed?: (client: QueryClient) => void; client?: QueryClient };
const newClient = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });
async function mount(stored: Stored = {}, { fields = EVENT_FIELDS, readOnly = false, role = 'editor', siteLoaded = true, seed, client = newClient() }: Options = {}) {
  seed?.(client);
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  const loadSite = () => client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'Europe/Berlin', effective_render_mode: 'live', automatic_publishing: true, languages: [] });
  if (siteLoaded) loadSite();
  client.setQueryData(contentModelQuery.queryKey, EVENT_MODEL);
  let changed: () => Stored = () => ({});
  let submit = async () => {};
  function Host() {
    const form = useForm<{ fields: FieldValues }>({
      resolver: zodResolver(z.object({ fields: fieldsSchema(fields) })),
      defaultValues: { fields: fieldValues(fields, stored) },
    });
    changed = () => changedFields(fields, form.getValues('fields'), stored);
    submit = form.handleSubmit(() => {});
    return (
      <FormProvider {...form}>
        <CustomFields fields={fields} readOnly={readOnly} />
      </FormProvider>
    );
  }
  const root = createRoot(document.body.appendChild(document.createElement('div')));
  await act(async () =>
    root.render(
      <QueryClientProvider client={client}>
        <Host />
      </QueryClientProvider>,
    ),
  );
  await settle();
  return {
    changed: () => changed(),
    loadSite: async () => {
      await act(async () => loadSite());
      await settle();
    },
    submit: async () => {
      await act(async () => submit());
      await settle();
    },
    unmount: () => act(async () => root.unmount()),
  };
}

function q<T extends HTMLElement>(sel: string): T {
  const el = document.querySelector<T>(sel);
  if (!el) throw new Error(`no ${sel}`);
  return el;
}
const row = (key: string) => {
  const el = q(`#field-${key}`).closest<HTMLElement>('.ed-cf');
  if (!el) throw new Error(`no row for ${key}`);
  return el;
};
async function click(el: HTMLElement) {
  await act(async () => el.click());
  await settle();
}
const hasSetValue = (v: unknown): v is { setValue: (value: string) => void } => typeof v === 'object' && v !== null && 'setValue' in v;
async function type(sel: string, value: string) {
  const input = q<HTMLInputElement | HTMLTextAreaElement>(sel);
  await act(async () => {
    input.value = value;
    // React skips an input event whose value its tracker already holds.
    if ('_valueTracker' in input && hasSetValue(input._valueTracker)) input._valueTracker.setValue(`not ${value}`);
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}
function option(label: string): HTMLElement {
  const found = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find((el) => el.textContent?.includes(label));
  if (!found) throw new Error(`no option ${label}`);
  return found;
}
// Base UI opens a select and picks an item on a pointer press, not on click() alone.
async function press(el: HTMLElement) {
  await act(async () => {
    for (const name of ['pointerdown', 'mousedown', 'pointerup', 'mouseup'] as const) {
      const init = { bubbles: true, cancelable: true, button: 0 };
      el.dispatchEvent(name.startsWith('pointer') ? new PointerEvent(name, { ...init, pointerType: 'mouse' }) : new MouseEvent(name, init));
    }
    el.click();
  });
  await settle();
}

test('every field shows its label, its help text and whether it is required', async () => {
  const page = await mount();
  try {
    expect([...document.querySelectorAll('.ed-cf')]).toHaveLength(EVENT_FIELDS.length);
    for (const f of EVENT_FIELDS) expect(row(f.key).textContent).toContain(f.label);
    const venue = q('#field-venue');
    expect(row('venue').textContent).toContain('The name on the door.');
    expect(venue.getAttribute('aria-required')).toBe('true');
    const label = q(`#${venue.getAttribute('aria-labelledby')}`);
    expect(label.textContent).toContain('(required)');
    expect(row('directions').textContent).not.toContain('(required)');
    // Only the field the site never shows says so.
    expect(EVENT_FIELDS.map((f) => f.key).filter((key) => row(key).textContent?.includes(' Not public'))).toEqual(['budget_note']);
    expect(q(`#${venue.getAttribute('aria-describedby')}`).textContent).toBe('The name on the door.');
  } finally {
    await page.unmount();
  }
});

test('text, number, date, address and yes/no fields are edited and sent in the kind the API stores', async () => {
  const page = await mount({ free: true });
  try {
    await type('#field-venue', 'Barn');
    await type('#field-directions', 'Left,\nthen right');
    await type('#field-seats', '19.90');
    await type('#field-starts_on', '2027-01-31');
    await type('#field-tickets', 'https://example.com');
    await type('#field-contact', 'a@example.com');
    await click(q('#field-free input'));
    await page.submit();
    expect(page.changed()).toEqual({
      venue: 'Barn',
      directions: 'Left,\nthen right',
      seats: 19.9,
      starts_on: '2027-01-31',
      tickets: 'https://example.com',
      contact: 'a@example.com',
      free: false,
    });
    expect(document.querySelectorAll('.ui-error')).toHaveLength(0);
  } finally {
    await page.unmount();
  }
});

test('a number refuses text and the message sits under the field, which takes focus', async () => {
  const page = await mount();
  try {
    await type('#field-seats', 'many');
    await page.submit();
    expect(row('seats').querySelector('.ui-error')?.textContent).toBe('Seats must be a number');
    expect(q('#field-seats').getAttribute('aria-invalid')).toBe('true');
    expect(document.activeElement).toBe(q('#field-seats'));
  } finally {
    await page.unmount();
  }
});

test('a select offers its options by label and can be emptied', async () => {
  const page = await mount({ level: 'intro' });
  try {
    const trigger = q('#field-level button');
    expect(trigger.textContent).toBe('Introduction');
    await press(trigger);
    expect([...document.querySelectorAll('[role="option"]')].map((o) => o.textContent)).toEqual(['None', 'Introduction', 'Expert']);
    await press(option('Expert'));
    expect(page.changed()).toEqual({ level: 'expert' });
    await press(trigger);
    await press(option('None'));
    expect(page.changed()).toEqual({ level: null });
  } finally {
    await page.unmount();
  }
});

test('a multiselect holds its items as chips and enforces how many', async () => {
  const page = await mount({ topics: ['go'] });
  try {
    await press(q('#field-topics input'));
    await press(option('Web'));
    await press(option('Operations'));
    expect(page.changed()).toEqual({ topics: ['go', 'web', 'ops'] });
    await page.submit();
    expect(row('topics').querySelector('.ui-error')?.textContent).toBe('Topics must have at most 2 items');
    await click(q('#field-topics [aria-label="Remove Go"]'));
    expect(page.changed()).toEqual({ topics: ['web', 'ops'] });
    await page.submit();
    expect(row('topics').querySelector('.ui-error')).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('a date and time is shown in the site time zone, sent as a moment and can be cleared', async () => {
  const page = await mount({ doors_open: '2027-01-31T08:00:00Z' });
  try {
    expect(q('#field-doors_open .dtp-trigger').textContent).toContain('09:00');
    await click(q('#field-doors_open .dtp-trigger'));
    await type('.dtp-popover input[type="time"]', '10:30');
    expect(page.changed()).toEqual({ doors_open: '2027-01-31T09:30:00.000Z' });
    await click(q('[aria-label="Clear Doors open"]'));
    expect(page.changed()).toEqual({ doors_open: null });
  } finally {
    await page.unmount();
  }
});

test('a date and time waits for the site time zone, which decides what a picked time means', async () => {
  const answer = globalThis.fetch;
  globalThis.fetch = Object.assign(
    (input: Parameters<typeof fetch>[0], init?: RequestInit) => (String(input).endsWith('/site') ? new Promise<Response>(() => {}) : answer(input, init)),
    { preconnect: realFetch.preconnect },
  );
  const page = await mount({ doors_open: '2027-01-31T08:00:00Z' }, { siteLoaded: false });
  try {
    const trigger = () => q<HTMLButtonElement>('#field-doors_open .dtp-trigger');
    expect(trigger().disabled).toBe(true);
    await page.loadSite();
    expect(trigger().disabled).toBe(false);
    expect(trigger().textContent).toContain('09:00');
  } finally {
    await page.unmount();
  }
});

test('a date and time stays closed when the site time zone cannot be read, until a retry reads it', async () => {
  const answer = globalThis.fetch;
  let down = true;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (!String(input).endsWith('/site')) return answer(input, init);
      if (down) return new Response('{}', { status: 500 });
      return Response.json({ data: { name: 'Site', site_url: 'http://site.test', timezone: 'Europe/Berlin', effective_render_mode: 'live', automatic_publishing: true, languages: [] } });
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount({ doors_open: '2027-01-31T08:00:00Z' }, { siteLoaded: false });
  try {
    await settle();
    const trigger = () => q<HTMLButtonElement>('#field-doors_open .dtp-trigger');
    expect(trigger().disabled).toBe(true);
    expect(row('doors_open').textContent).toContain('Could not load the site’s time zone.');
    down = false;
    const retry = [...row('doors_open').querySelectorAll('button')].find((b) => b.textContent === 'Retry');
    if (!retry) throw new Error('no Retry');
    await click(retry);
    await settle();
    expect(trigger().disabled).toBe(false);
    expect(trigger().textContent).toContain('09:00');
  } finally {
    await page.unmount();
  }
});

test('a time the clock change skips is refused instead of moved', async () => {
  const page = await mount({ doors_open: '2027-03-28T10:00:00Z' });
  try {
    await click(q('#field-doors_open .dtp-trigger'));
    await type('.dtp-popover input[type="time"]', '02:30');
    await page.submit();
    expect(row('doors_open').textContent).toContain('because the clocks change');
  } finally {
    await page.unmount();
  }
});

test('a media field shows the file, changes it from the media picker and removes it', async () => {
  const page = await mount({ poster: 'm1' });
  try {
    expect(row('poster').textContent).toContain('m1.png');
    await click(q('#field-poster'));
    expect(requested.some((path) => path.includes('/media?') && path.includes('mime=image%2F*'))).toBe(true);
    await click(q('.ed-media-item'));
    expect(page.changed()).toEqual({ poster: 'm2' });
    await click(q('.ed-cf [aria-label^="Remove"]'));
    expect(page.changed()).toEqual({ poster: null });
    expect(row('poster').textContent).toContain('Choose from media');
  } finally {
    await page.unmount();
  }
});

test('a media field is read-only without access to the media library', async () => {
  const page = await mount({ poster: 'm1' }, { role: 'contributor' });
  try {
    expect(requested.filter((path) => path.includes('/media'))).toEqual([]);
    expect(row('poster').textContent).toContain('File chosen');
    expect(row('poster').querySelector('button:not(:disabled)')).toBeNull();
  } finally {
    await page.unmount();
  }
});

const linkRows = (key: string) => [...row(key).querySelectorAll('.ed-ref')].map((el) => el.textContent);
// The search waits for a pause in typing, then asks.
async function searched() {
  await act(async () => new Promise((resolve) => setTimeout(resolve, 220)));
  await settle();
}

const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')];
// The last row, which asks for the next matches. It is no match itself.
const moreRow = () => options().find((el) => /^(Load more|Loading|Could not load more)/.test(el.textContent ?? ''));
const offered = () => options().flatMap((el) => (el === moreRow() ? [] : [el.textContent]));
async function key(sel: string, name: string) {
  await act(async () => q(sel).dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })));
}
// Answers entry lists itself and leaves every other request to the server above.
function answerLists(answer: (asked: URLSearchParams) => Response | Promise<Response>) {
  const server = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      return url.pathname.endsWith('/entries') ? answer(url.searchParams) : server(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
}

test('a reference shows each linked entry by title, status and language, and never an id', async () => {
  const page = await mount({ host: uid('old'), speakers: [uid('p2'), uid('gone'), uid('shut')] });
  try {
    expect(linkRows('host')).toEqual(['Old friendDraftEN']);
    expect(linkRows('speakers')).toEqual(['GracePublishedDE', 'Missing', "Entry you can't open"]);
  } finally {
    await page.unmount();
  }
});

test('a link to a deleted entry stays until it is removed', async () => {
  const page = await mount({ speakers: [uid('p2'), uid('gone')] });
  try {
    expect(row('speakers').textContent).toContain('Remove the missing link');
    await press(q('#field-speakers input'));
    await press(option('Linus'));
    expect(page.changed()).toEqual({ speakers: [uid('p2'), uid('gone'), uid('p3')] });
    await click(q('#field-speakers [aria-label="Remove Missing"]'));
    expect(page.changed()).toEqual({ speakers: [uid('p2'), uid('p3')] });
    expect(row('speakers').textContent).not.toContain('Remove the missing link');
    expect(q('#field-speakers [role="status"].visually-hidden').textContent).toBe('Missing removed');
    expect(document.activeElement).toBe(q('#field-speakers input'));
  } finally {
    await page.unmount();
  }
});

test('the reference search asks the server for entries of the type outside the trash', async () => {
  const page = await mount({ speakers: [uid('p2')] }, { fields: EVENT_FIELDS.filter((f) => f.key === 'speakers') });
  try {
    const lists = () => requested.flatMap((path) => (path.includes('/entries?') ? [new URLSearchParams(path.split('?')[1])] : []));
    expect(lists().map((l) => [l.get('type'), l.get('in_trash'), l.get('q')])).toEqual([['person', 'false', null]]);
    await press(q('#field-speakers input'));
    expect(offered()).toEqual(['AdaDraft · EN', 'GracePublished · DE', 'LinusDraft · EN']);
    expect(moreRow()?.textContent).toBe('Load more997 left');
    await type('#field-speakers input', 'zed');
    await searched();
    expect(lists().at(-1)?.get('q')).toBe('zed');
    expect(offered()).toEqual(['ZedDraft · EN']);
    await press(option('Zed'));
    // The entry already linked is not among the matches and stays.
    expect(page.changed()).toEqual({ speakers: [uid('p2'), uid('zed')] });
    expect(linkRows('speakers')).toEqual(['GracePublishedDE', 'ZedDraftEN']);
  } finally {
    await page.unmount();
  }
});

test('matches of an earlier search cannot be chosen, by mouse or keyboard, until the typed one is answered', async () => {
  const zed = Promise.withResolvers<void>();
  answerLists(async (asked) => {
    if (asked.get('q') === 'zed') await zed.promise;
    const found = PEOPLE.filter((p) => ((p.slug === 'zed') === (asked.get('q') === 'zed')));
    return Response.json({ data: found, total: found.length });
  });
  const page = await mount({ host: uid('p2') });
  try {
    for (const asked of [false, true]) {
      await press(q('#field-host input'));
      await type('#field-host input', 'zed');
      if (asked) await searched();
      expect(offered()).toEqual([]);
      expect(q('.ui-empty-row').textContent).toBe('Searching…');
      // Enter with no option to choose closes the list and empties the box.
      await key('#field-host input', 'ArrowDown');
      await key('#field-host input', 'Enter');
      expect(page.changed()).toEqual({});
    }
    zed.resolve();
    await press(q('#field-host input'));
    await type('#field-host input', 'zed');
    await searched();
    expect(offered()).toEqual(['ZedDraft · EN']);
    await key('#field-host input', 'ArrowDown');
    await key('#field-host input', 'Enter');
    expect(page.changed()).toEqual({ host: uid('zed') });
  } finally {
    await page.unmount();
  }
});

const loadMore = async () => {
  const row = moreRow();
  if (!row) throw new Error('no row that loads more');
  await press(row);
};

test('every match can be reached: the last row loads the next ones, reads none twice and keeps the search', async () => {
  const lees = Array.from({ length: 60 }, (_, i) => person(`lee${i}`, `Lee ${i}`));
  const asked: string[] = [];
  let down = false;
  answerLists((params) => {
    if (params.get('q') !== 'lee') return Response.json({ data: PEOPLE.slice(0, 3), total: 3 });
    asked.push(params.get('cursor') ?? 'the first page');
    return down ? Response.json({ detail: 'down' }, { status: 500 }) : pageOf(lees, params);
  });
  const page = await mount({ speakers: [uid('p2')] }, { fields: EVENT_FIELDS.filter((f) => f.key === 'speakers') });
  try {
    await press(q('#field-speakers input'));
    expect(moreRow()).toBeUndefined();
    await type('#field-speakers input', 'lee');
    await searched();
    expect(offered()).toHaveLength(25);
    expect(moreRow()?.textContent).toBe('Load more35 left');
    down = true;
    await loadMore();
    expect(moreRow()?.textContent).toBe('Could not load more. Try again35 left');
    down = false;
    await loadMore();
    expect(offered()).toHaveLength(50);
    expect(moreRow()?.textContent).toBe('Load more10 left');
    for (let i = 0; i < 60 && !moreRow()?.hasAttribute('data-highlighted'); i++) await key('#field-speakers input', 'ArrowDown');
    await key('#field-speakers input', 'Enter');
    await settle();
    expect(offered()).toHaveLength(60);
    expect(moreRow()).toBeUndefined();
    expect(asked).toEqual(['the first page', uid('lee24'), uid('lee24'), uid('lee49')]);
    expect(q<HTMLInputElement>('#field-speakers input').value).toBe('lee');
    expect(page.changed()).toEqual({});
    const last = options().at(-1);
    if (last) await press(last);
    expect(page.changed()).toEqual({ speakers: [uid('p2'), uid('lee59')] });
  } finally {
    await page.unmount();
  }
});

test('matches that go away or arrive while more are read hide no other one', async () => {
  for (const came of [[], [person('new', 'Lee new')]]) {
    const lees = Array.from({ length: 28 }, (_, i) => person(`lee${i}`, `Lee ${i}`));
    let reads = 0;
    answerLists((params) => {
      // Before every later read somebody deletes the newest match, and may create another.
      if (reads++ > 0) lees.splice(0, 1, ...came);
      return pageOf(lees, params);
    });
    const page = await mount({}, { fields: EVENT_FIELDS.filter((f) => f.key === 'speakers') });
    try {
      await press(q('#field-speakers input'));
      await loadMore();
      expect(offered().slice(-3)).toEqual(['Lee 25Draft · EN', 'Lee 26Draft · EN', 'Lee 27Draft · EN']);
      expect(moreRow()).toBeUndefined();
    } finally {
      await page.unmount();
      document.body.innerHTML = '';
    }
  }
});

const readBefore = (client: QueryClient) => {
  for (const [name, title] of [['gone', 'Farewell'], ['shut', 'Closed'], ['down', 'Kept']] as const) {
    client.setQueryData(linkedEntryQuery(uid(name)).queryKey, { title, status: 'draft', lang: 'en' });
  }
  client.setQueryData<unknown>(chosenMediaQuery('m0').queryKey, image('m0'));
};

test('an entry deleted or closed to the reader since it was last read shows no title', async () => {
  const page = await mount({ speakers: [uid('gone'), uid('shut')], poster: 'm0' }, { seed: readBefore });
  try {
    expect(linkRows('speakers')).toEqual(['Missing', "Entry you can't open"]);
    expect(row('speakers').textContent).toContain('Remove the missing link');
    expect(row('poster').textContent).toContain('File not found');
    expect(row('poster').querySelector('img')).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('links that could not be read keep the titles read before', async () => {
  const page = await mount({ speakers: [uid('down'), uid('p1')] }, { seed: readBefore });
  try {
    expect(linkRows('speakers')).toEqual(['KeptDraftEN', 'Could not load this entry']);
    expect(row('speakers').textContent).not.toContain('Remove the missing link');
  } finally {
    await page.unmount();
  }
});

const linksAsked = () => requested.flatMap((path) => (path.includes('/entries/') ? [new URL(path, 'http://localhost').searchParams.get('ids')?.split(',')] : []));

test('the links of every field are read in one request, 50 at most, and a new one alone', async () => {
  const page = await mount({ host: uid('old'), speakers: [uid('p2'), uid('p3')] });
  try {
    expect(linksAsked()).toEqual([[uid('old'), uid('p2'), uid('p3')]]);
    await press(q('#field-speakers input'));
    await press(option('Ada'));
    expect(linksAsked().slice(1)).toEqual([[uid('p1')]]);
    expect(linkRows('speakers')).toEqual(['GracePublishedDE', 'LinusDraftEN', 'AdaDraftEN']);
  } finally {
    await page.unmount();
  }
  requested = [];
  const many = await mount({ speakers: Array.from({ length: 60 }, (_, i) => uid(`lee${i}`)) });
  try {
    expect(linksAsked().map((ids) => ids?.length)).toEqual([50, 10]);
    expect(linkRows('speakers')).toEqual(Array.from({ length: 60 }, () => 'LeeDraftEN'));
  } finally {
    await many.unmount();
  }
});

test('a file closed to the reader since it was last read shows neither its name nor its picture', async () => {
  const seed = (client: QueryClient) => client.setQueryData<unknown>(chosenMediaQuery('m7').queryKey, image('m7'));
  const page = await mount({ poster: 'm7' }, { seed });
  try {
    expect(row('poster').textContent).toContain("File you can't see");
    expect(row('poster').textContent).not.toContain('m7.png');
    expect(row('poster').querySelector('img')).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('titles read before go when the server refuses to read the links again', async () => {
  const seed = (client: QueryClient) => client.setQueryData<unknown>(linkedEntryQuery(uid('deny')).queryKey, person('deny', 'Secret plans'));
  const page = await mount({ speakers: [uid('deny')] }, { seed });
  try {
    expect(linkRows('speakers')).toEqual(["Entry you can't open"]);
    expect(row('speakers').textContent).not.toContain('Secret plans');
  } finally {
    await page.unmount();
  }
});

test('a permission taken away hides the pictures and titles already on screen', async () => {
  let client: QueryClient | undefined;
  const page = await mount({ host: uid('p1'), poster: 'm2' }, { seed: (made) => (client = made) });
  try {
    expect(row('poster').querySelector('img')).not.toBeNull();
    expect(linkRows('host')).toEqual(['AdaDraftEN']);
    const profile = profileFor('editor');
    await act(async () => client?.setQueryData(sessionQuery.queryKey, { ...profile, capabilities: profile.capabilities.filter((c) => c !== 'media:upload' && c !== 'entries:read') }));
    await settle();
    expect(row('poster').querySelector('img')).toBeNull();
    expect(row('poster').textContent).not.toContain('m2.png');
    expect(row('poster').textContent).toContain('File chosen');
    expect(linkRows('host')).toEqual(["Entry you can't open"]);
    expect(document.querySelector('#field-host input')).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('a refused Load more leaves no title or picture of the pages before it', async () => {
  const files = Array.from({ length: 60 }, (_, i) => image(`f${i}`));
  const server = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (url.searchParams.has('cursor')) return Response.json({ detail: 'forbidden' }, { status: 403 });
      return url.pathname.endsWith('/media') ? pageOf(files, url.searchParams) : server(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount({ host: uid('old'), poster: 'm1' });
  const more = (within: string) => [...document.querySelectorAll<HTMLElement>(within)].find((el) => / left/.test(el.textContent ?? ''));
  try {
    await press(q('#field-host input'));
    expect(document.querySelectorAll('[role="option"]').length).toBeGreaterThan(1);
    const next = more('[role="option"]');
    if (!next) throw new Error('no Load more among the entries');
    await press(next);
    await settle();
    expect(document.body.textContent).not.toContain('Grace');
    await act(async () => q('#field-host input').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
    await click(q('#field-poster'));
    expect(document.querySelectorAll('.ed-media-item').length).toBe(50);
    const button = more('[role="dialog"] button');
    if (!button) throw new Error('no Load more among the files');
    await click(button);
    expect(document.querySelectorAll('.ed-media-item').length).toBe(0);
  } finally {
    await page.unmount();
  }
});

test('dots left in a field that became a reference or a file ask for no list, read as missing and spoil no other link', async () => {
  const page = await mount({ host: '.', speakers: [uid('p2')], poster: '..' });
  try {
    expect(linkRows('host')).toEqual(['Missing']);
    expect(linkRows('speakers')).toEqual(['GracePublishedDE']);
    expect(row('poster').textContent).toContain('File not found');
  } finally {
    await page.unmount();
  }
});

test('text left in a field that became a reference or a file reads as missing and can be removed', async () => {
  const page = await mount({ host: '#1 guest', poster: '#1' });
  try {
    expect(linkRows('host')).toEqual(['Missing']);
    expect(row('host').textContent).toContain('Remove the missing link');
    expect(row('poster').textContent).toContain('File not found');
    await click(q('#field-host [aria-label="Remove Missing"]'));
    expect(page.changed()).toEqual({ host: null });
  } finally {
    await page.unmount();
  }
});

test('a deleted file stays "not found" when a later read fails, also in a field opened after that', async () => {
  const server = globalThis.fetch;
  let status = 200;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) =>
      status !== 200 && String(input).endsWith('/media/m5') ? Response.json({ detail: 'no' }, { status }) : server(input, init),
    { preconnect: realFetch.preconnect },
  );
  const client = newClient();
  const readAgain = async (answer: number) => {
    status = answer;
    await act(async () => client.refetchQueries({ queryKey: mediaKeys.detail('m5') }));
    await settle();
  };
  const expectMissing = () => {
    expect(row('poster').textContent).toContain('File not found');
    expect(row('poster').textContent).not.toContain('m5.png');
    expect(row('poster').querySelector('img')).toBeNull();
  };
  let page = await mount({ poster: 'm5' }, { client });
  try {
    expect(row('poster').textContent).toContain('m5.png');
    await readAgain(500);
    expect(row('poster').textContent).toContain('m5.png');
    await readAgain(404);
    expectMissing();
    await readAgain(500);
    expectMissing();
    await page.unmount();
    document.body.innerHTML = '';
    page = await mount({ poster: 'm5' }, { client });
    expectMissing();
    await readAgain(200);
    expect(row('poster').textContent).toContain('m5.png');
  } finally {
    await page.unmount();
  }
});

test('the media picker offers no file of an earlier search', async () => {
  const next = Promise.withResolvers<void>();
  const server = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      if (String(input).includes('q=menu')) await next.promise;
      return server(input, init);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount({ poster: 'm1' });
  try {
    await click(q('#field-poster'));
    expect(document.querySelectorAll('.ed-media-item')).toHaveLength(1);
    await type('[role="dialog"] input', 'menu');
    expect(document.querySelectorAll('.ed-media-item')).toHaveLength(0);
    expect(q('[role="dialog"]').textContent).toContain('Loading…');
    next.resolve();
    await settle();
    expect(document.querySelectorAll('.ed-media-item')).toHaveLength(1);
  } finally {
    await page.unmount();
  }
});

test('the media picker reaches every file that matches: Load more adds the next ones and focuses the first of them', async () => {
  const files = Array.from({ length: 60 }, (_, i) => image(`f${i}`));
  const asked: string[] = [];
  let down = false;
  const server = globalThis.fetch;
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
      const url = new URL(String(input), 'http://localhost');
      if (!url.pathname.endsWith('/media')) return server(input, init);
      asked.push(url.searchParams.get('cursor') ?? 'the first page');
      return down ? Response.json({ detail: 'down' }, { status: 500 }) : pageOf(files, url.searchParams);
    },
    { preconnect: realFetch.preconnect },
  );
  const page = await mount({ poster: 'm1' });
  const items = () => [...document.querySelectorAll<HTMLElement>('.ed-media-item')];
  const more = () => [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')].find((el) => / left\)$/.test(el.textContent ?? ''));
  const press = async () => {
    const button = more();
    if (!button) throw new Error('no Load more');
    button.focus();
    await click(button);
  };
  try {
    await click(q('#field-poster'));
    expect([items().length, more()?.textContent]).toEqual([50, 'Load more (10 left)']);
    down = true;
    await press();
    expect([items().length, more()?.textContent]).toEqual([50, 'Could not load more. Try again (10 left)']);
    down = false;
    await press();
    expect([items().length, more()]).toEqual([60, undefined]);
    expect(asked).toEqual(['the first page', 'f49', 'f49']);
    expect(document.activeElement).toBe(items()[50] ?? null);
    const last = items().at(-1);
    if (last) await click(last);
    expect(page.changed()).toEqual({ poster: 'f59' });
  } finally {
    await page.unmount();
  }
});

const moreFiles = () => {
  const button = [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')].find((el) => / left\)$/.test(el.textContent ?? ''));
  if (!button) throw new Error('no Load more');
  return button;
};
const pickerSearch = () => q<HTMLInputElement>('[role="dialog"] input');
for (const [how, meanwhile, focused] of [
  ['stays in the search when it went there before the next files came', async () => act(async () => pickerSearch().focus()), pickerSearch],
  [
    'stays where it is when the picker was closed and opened again meanwhile',
    async () => {
      await act(async () => q('[role="dialog"]').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })));
      await settle();
      expect(document.querySelector('.ed-media-item')).toBeNull();
      await click(q('#field-poster'));
      await act(async () => pickerSearch().focus());
    },
    pickerSearch,
  ],
  [
    'moves on when it came back to Load more in time',
    async () => {
      await act(async () => pickerSearch().focus());
      await act(async () => moreFiles().focus());
    },
    () => document.querySelectorAll('.ed-media-item')[50],
  ],
] as const) {
  test(`focus in the media picker ${how}`, async () => {
    const files = Array.from({ length: 60 }, (_, i) => image(`f${i}`));
    const next = Promise.withResolvers<void>();
    const server = globalThis.fetch;
    globalThis.fetch = Object.assign(
      async (input: Parameters<typeof fetch>[0], init?: RequestInit) => {
        const url = new URL(String(input), 'http://localhost');
        if (!url.pathname.endsWith('/media')) return server(input, init);
        if (url.searchParams.get('cursor')) await next.promise;
        return pageOf(files, url.searchParams);
      },
      { preconnect: realFetch.preconnect },
    );
    const page = await mount({ poster: 'm1' });
    try {
      await click(q('#field-poster'));
      await click(moreFiles());
      await meanwhile();
      next.resolve();
      await settle();
      expect(document.querySelectorAll('.ed-media-item')).toHaveLength(60);
      expect(document.activeElement).toBe(focused() ?? null);
    } finally {
      await page.unmount();
    }
  });
}

test('a field that takes one entry replaces it with the next choice', async () => {
  const page = await mount({ host: uid('old') });
  try {
    await press(q('#field-host input'));
    await press(option('Ada'));
    expect(page.changed()).toEqual({ host: uid('p1') });
    expect(document.querySelector('[role="option"]')).toBeNull();
    expect(row('host').querySelector('[aria-label^="Move"]')).toBeNull();
    await click(q('#field-host [aria-label="Remove Ada"]'));
    expect(page.changed()).toEqual({ host: null });
  } finally {
    await page.unmount();
  }
});

test('several links keep their stored order and move with the buttons, which keep focus', async () => {
  const page = await mount({ speakers: [uid('p2'), uid('p1'), uid('p3')] });
  try {
    const titles = () => [...row('speakers').querySelectorAll('.ed-ref-title')].map((el) => el.textContent);
    expect(titles()).toEqual(['Grace', 'Ada', 'Linus']);
    const up = q('#field-speakers [aria-label="Move Linus up"]');
    up.focus();
    await click(up);
    await click(up);
    expect(titles()).toEqual(['Linus', 'Grace', 'Ada']);
    expect(document.activeElement).toBe(up);
    expect(up.getAttribute('aria-disabled')).toBe('true');
    expect(q('#field-speakers [role="status"].visually-hidden').textContent).toBe('Linus, 1 of 3');
    await click(up);
    expect(page.changed()).toEqual({ speakers: [uid('p3'), uid('p2'), uid('p1')] });
  } finally {
    await page.unmount();
  }
});

test('Escape in a closed picker keeps what is chosen', async () => {
  const page = await mount({ topics: ['go'], speakers: [uid('p2'), uid('p1')] });
  try {
    for (const key of ['topics', 'speakers']) {
      const input = q(`#field-${key} input`);
      input.focus();
      await act(async () => input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })));
    }
    expect(page.changed()).toEqual({});
  } finally {
    await page.unmount();
  }
});

test('a media field offers the files of its own types, documents included', async () => {
  const handout = field('handout', 'media', { allowed_mime_types: ['application/pdf'] });
  const page = await mount({ handout: 'm9' }, { fields: [handout] });
  try {
    expect(q('.ed-cf').textContent).toContain('handout.pdf');
    await click(q('#field-handout'));
    expect(requested.filter((path) => path.includes('/media?')).map((path) => new URLSearchParams(path.split('?')[1]).get('mime'))).toEqual(['application/pdf']);
    expect(q('[role="dialog"]').textContent).toContain('Files uploaded on the Media screen.');
    const search = q('[role="dialog"] input');
    expect([search.getAttribute('aria-label'), search.getAttribute('aria-labelledby')]).toEqual(['Search media', null]);
    expect(q('.ed-media-item').textContent).toBe('PDFmenu.pdf');
    await click(q('.ed-media-item'));
    expect(page.changed()).toEqual({ handout: 'm8' });
    await click(q('.ed-cf [aria-label^="Remove"]'));
    expect(page.changed()).toEqual({ handout: null });
  } finally {
    await page.unmount();
  }
});

test('read-only fields show their values and cannot be changed', async () => {
  const page = await mount({ venue: 'Hall', level: 'expert', topics: ['go'], free: true, poster: 'm1', host: uid('p1'), doors_open: '2027-01-31T08:00:00Z' }, { readOnly: true });
  try {
    expect(q<HTMLInputElement>('#field-venue').value).toBe('Hall');
    expect(row('level').textContent).toContain('Expert');
    expect(row('topics').textContent).toContain('Go');
    expect(q('.ed-cfs').querySelectorAll('[aria-label^="Clear"], [aria-label^="Remove"]')).toHaveLength(0);
    const open = [...q('.ed-cfs').querySelectorAll<HTMLElement>('input, textarea, button, [role="switch"]')].filter(
      (el) => !el.matches(':disabled, [aria-disabled="true"], [data-disabled], [aria-hidden="true"], [tabindex="-1"]'),
    );
    expect(open.map((el) => el.outerHTML)).toEqual([]);
  } finally {
    await page.unmount();
  }
});

test('a field added to the model shows with no change to the admin', async () => {
  const page = await mount({}, { fields: [...EVENT_FIELDS, field('dress_code', 'text', { label: 'Dress code', help: 'As printed on the ticket.' })] });
  try {
    expect(row('dress_code').textContent).toContain('As printed on the ticket.');
  } finally {
    await page.unmount();
  }
});

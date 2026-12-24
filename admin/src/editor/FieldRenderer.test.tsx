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
import type { Entry } from '../entries';
import { siteQuery } from '../nav';
import { profileFor } from '../test-capabilities';
import { EVENT_FIELDS, EVENT_MODEL, field } from '../test-content-model';
import { CustomFields } from './CustomFields';
import { changedFields, type FieldValues, fieldsSchema, fieldValues } from './custom-fields';

const realFetch = globalThis.fetch;
const person = (id: string, title: string) => ({ id, type: 'person', title, slug: id, lang: 'en', status: 'draft' });
const image = (id: string) => ({ id, filename: `${id}.png`, mime: 'image/png', url: `/${id}.png` });
let requested: string[] = [];
beforeEach(() => {
  requested = [];
  globalThis.fetch = Object.assign(
    async (input: Parameters<typeof fetch>[0]) => {
      const url = new URL(String(input), 'http://localhost');
      requested.push(`${url.pathname}${url.search}`);
      if (url.pathname.endsWith('/entries')) return Response.json({ data: [person('p1', 'Ada'), person('p2', 'Grace'), person('p3', 'Linus')], total: 3 });
      if (url.pathname.endsWith('/entries/gone')) return Response.json({ detail: 'not found' }, { status: 404 });
      if (url.pathname.endsWith('/entries/old')) return Response.json({ data: person('old', 'Old friend') });
      const file = /\/media\/(m\d)$/.exec(url.pathname)?.[1];
      if (file === 'm9') return Response.json({ data: { id: file, filename: 'handout.pdf', mime: 'application/pdf', url: '/handout.pdf' } });
      if (file) return Response.json({ data: image(file) });
      if (url.pathname.endsWith('/media')) return Response.json({ data: [image('m2')], total: 1 });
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
type Options = { fields?: ContentField[]; readOnly?: boolean; role?: Profile['role']; siteLoaded?: boolean };
async function mount(stored: Stored = {}, { fields = EVENT_FIELDS, readOnly = false, role = 'editor', siteLoaded = true }: Options = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(sessionQuery.queryKey, profileFor(role));
  const loadSite = () => client.setQueryData(siteQuery.queryKey, { name: 'Site', site_url: 'http://site.test', timezone: 'Europe/Berlin', languages: [] });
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
      return Response.json({ data: { name: 'Site', site_url: 'http://site.test', timezone: 'Europe/Berlin', languages: [] } });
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

test('reference fields list the entries of their type by title and never show an id', async () => {
  const page = await mount({ host: 'old', speakers: ['p2', 'gone'] });
  try {
    expect(requested.some((path) => path.includes('type=person'))).toBe(true);
    expect(row('host').textContent).toContain('Old friend');
    expect(row('speakers').textContent).toContain('Grace');
    expect(row('speakers').textContent).toContain('Missing entry');
    await press(q('#field-host input'));
    await press(option('Ada'));
    expect(page.changed()).toEqual({ host: 'p1' });
    expect(document.querySelector('[role="option"]')).toBeNull();
    await click(q('#field-speakers [aria-label="Remove Missing entry"]'));
    expect(page.changed()).toEqual({ host: 'p1', speakers: ['p2'] });
  } finally {
    await page.unmount();
  }
});

test('a multiple reference keeps the stored order and appends a new choice', async () => {
  const page = await mount({ speakers: ['p2', 'p1'] });
  try {
    const chips = () => [...row('speakers').querySelectorAll('.ui-chip')].map((chip) => chip.firstChild?.textContent);
    expect(chips()).toEqual(['Grace', 'Ada']);
    await press(q('#field-speakers input'));
    await press(option('Linus'));
    expect(page.changed()).toEqual({ speakers: ['p2', 'p1', 'p3'] });
  } finally {
    await page.unmount();
  }
});

test('a file field with no replacement in the admin has no Remove', async () => {
  const handout = field('handout', 'media', { allowed_mime_types: ['application/pdf'] });
  const page = await mount({ handout: 'm9' }, { fields: [handout] });
  try {
    const handoutRow = q('.ed-cf');
    expect(handoutRow.textContent).toContain('handout.pdf');
    expect(handoutRow.querySelector('[aria-label^="Remove"]')).toBeNull();
  } finally {
    await page.unmount();
  }
});

test('read-only fields show their values and cannot be changed', async () => {
  const page = await mount({ venue: 'Hall', level: 'expert', topics: ['go'], free: true, poster: 'm1', host: 'p1', doors_open: '2027-01-31T08:00:00Z' }, { readOnly: true });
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

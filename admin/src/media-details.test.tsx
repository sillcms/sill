/// <reference types="bun" />
import { afterAll, expect, mock, test } from 'bun:test';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import * as rhf from 'react-hook-form';
import { sessionQuery } from './api';
import { type MediaDetail, type MediaText, mediaKeys } from './media';
import { profileFor } from './test-capabilities';

// A save that fails with an error no field owns lands on root.server. Static
// markup cannot submit, so useForm reports that error while serverError is
// set. Bun's module mocks are process-wide, hence the flag and the restore.
const realRhf = { ...rhf };
const realUseForm = realRhf.useForm;
let serverError: string | undefined;
mock.module('react-hook-form', () => ({
  ...realRhf,
  useForm: (...args: Parameters<typeof realUseForm>) => {
    const form = realUseForm(...args);
    if (serverError === undefined) return form;
    return {
      ...form,
      formState: { ...form.formState, errors: { root: { server: { type: 'server', message: serverError } } } },
    };
  },
}));
const { MediaDetails } = await import('./media-details');
afterAll(() => {
  mock.module('react-hook-form', () => realRhf);
});

const item: MediaDetail = {
  id: '0f6c1c33-6d8e-4b8e-9a51-6a3c0d2f1b11',
  filename: 'tall.png',
  mime: 'image/png',
  size: 1000,
  width: 1200,
  height: 1600,
  alt: '',
  sha256: 'x',
  uploaded_by: null,
  uploaded_by_name: null,
  created_at: '2026-12-11T10:00:00Z',
  url: '/media/tall.png',
  caption: '',
  folder_id: null,
  focal_x: null,
  focal_y: null,
};
const text: MediaText = { lang: 'en', alt: '', caption: '', alt_fallback: false, caption_fallback: false };

test('the save error sits above the fields, not under the sticky Save bar (#326)', () => {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  client.setQueryData(mediaKeys.detail(item.id), item);
  client.setQueryData(mediaKeys.text(item.id, 'en'), text);
  serverError = 'Could not save.';
  let html: string;
  try {
    html = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MediaDetails id={item.id} lang="en" onClose={() => {}} />
      </QueryClientProvider>,
    );
  } finally {
    serverError = undefined;
  }
  const alert = html.indexOf('role="alert"');
  expect(html).toContain('Could not save.');
  expect(alert).toBeGreaterThan(-1);
  expect(alert).toBeLessThan(html.indexOf('Alt text · EN'));
  expect(alert).toBeLessThan(html.indexOf('class="ml-save"'));
});

test('Replace file offers only the file type and previews the current bytes', () => {
  const client = new QueryClient();
  client.setQueryData(sessionQuery.queryKey, profileFor('editor'));
  client.setQueryData(mediaKeys.detail(item.id), item);
  client.setQueryData(mediaKeys.text(item.id, 'en'), text);
  const html = renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MediaDetails id={item.id} lang="en" onClose={() => {}} />
    </QueryClientProvider>,
  );
  expect(html).toContain('Replace file');
  expect(html).toContain('type="file" accept="image/png"');
  expect(html).toContain('src="/media/tall.png?v=x"');
});

test('someone who only uploads changes the files they uploaded and no others', () => {
  const show = (uploadedBy: string) => {
    const client = new QueryClient();
    client.setQueryData(sessionQuery.queryKey, profileFor('author'));
    client.setQueryData(mediaKeys.detail(item.id), { ...item, uploaded_by: uploadedBy });
    client.setQueryData(mediaKeys.text(item.id, 'en'), text);
    return renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <MediaDetails id={item.id} lang="en" onClose={() => {}} />
      </QueryClientProvider>,
    );
  };
  const controls = ['Replace file', 'Delete', 'class="ml-save"', 'aria-label="Focal point"'];
  const own = show(profileFor('author').id);
  const other = show('someone-else');
  for (const control of controls) {
    expect(own).toContain(control);
    expect(other).not.toContain(control);
  }
  expect(other).toContain('Copy address');
});

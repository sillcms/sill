/// <reference types="bun" />
import { QueryClient } from '@tanstack/react-query';
import { describe, expect, test } from 'bun:test';
import { ApiError, type Fetcher } from './api';
import { type Media, mediaFoldersQuery, mediaListQuery, previewURL, replaceMediaFile, saveMediaText, setFocalPoint, uploadMedia } from './media';
import { mustAt } from './test-utils';

type Call = { url: string; method: string | undefined; headers: Headers; body: BodyInit | null | undefined };

function fakeFetch(responses: Record<string, () => Response>) {
  const calls: Call[] = [];
  const fetcher: Fetcher = async (url, init) => {
    calls.push({ url, method: init.method, headers: new Headers(init.headers), body: init.body });
    const respond = responses[`${init.method ?? 'GET'} ${url}`];
    if (!respond) throw new Error(`unexpected ${init.method} ${url}`);
    return respond();
  };
  return { calls, fetcher };
}

function json(status: number, body: unknown) {
  return () => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

const item: Media = {
  id: 'm1',
  filename: 'a.png',
  mime: 'image/png',
  size: 3,
  width: 1,
  height: 1,
  alt: '',
  caption: '',
  sha256: '',
  uploaded_by: null,
  created_at: '2026-12-09T10:00:00Z',
  url: '/media/a.png',
  folder_id: null,
  focal_x: null,
  focal_y: null,
};
const file = new File([new Uint8Array([1, 2, 3])], 'a.png', { type: 'image/png' });

describe('uploadMedia', () => {
  test('with signed uploads it puts the file at the grant and completes the upload', async () => {
    const { calls, fetcher } = fakeFetch({
      'POST /api/v1/admin/media/uploads': json(201, {
        id: 'g1',
        upload_url: 'https://bucket.test/pending/x',
        method: 'PUT',
        headers: { 'Content-Type': 'image/png' },
      }),
      'PUT https://bucket.test/pending/x': () => new Response(null, { status: 200 }),
      'POST /api/v1/admin/media/uploads/g1/complete': json(200, { data: item }),
    });
    expect(await uploadMedia(file, fetcher)).toEqual(item);
    expect(JSON.parse(String(mustAt(calls, 0).body))).toEqual({ filename: 'a.png', content_type: 'image/png', size: 3 });
    const put = mustAt(calls, 1);
    expect(put.body).toBe(file);
    expect(put.headers.get('Content-Type')).toBe('image/png');
    expect(calls).toHaveLength(3);
  });

  test('when storage cannot sign uploads it falls back to a multipart upload', async () => {
    const { calls, fetcher } = fakeFetch({
      'POST /api/v1/admin/media/uploads': json(501, { detail: 'signed uploads require MEDIA_DRIVER=s3' }),
      'POST /api/v1/admin/media': json(201, { data: item }),
    });
    expect(await uploadMedia(file, fetcher)).toEqual(item);
    const multipart = mustAt(calls, 1);
    if (!(multipart.body instanceof FormData)) throw new Error('want a FormData body');
    expect(multipart.body.get('file')).toBeInstanceOf(File);
    expect(multipart.headers.get('Content-Type')).toBeNull();
    expect(multipart.headers.get('X-CMS-CSRF')).toBe('1');
  });

  test('a refused file surfaces the server message and is not retried', async () => {
    const { calls, fetcher } = fakeFetch({
      'POST /api/v1/admin/media/uploads': json(422, { detail: 'unsupported file type' }),
    });
    const err = await uploadMedia(file, fetcher).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 422, message: 'unsupported file type' });
    expect(calls).toHaveLength(1);
  });

  test('a failed storage put stops before completing', async () => {
    const { calls, fetcher } = fakeFetch({
      'POST /api/v1/admin/media/uploads': json(201, { id: 'g1', upload_url: 'https://bucket.test/x', method: 'PUT', headers: {} }),
      'PUT https://bucket.test/x': () => new Response(null, { status: 403 }),
    });
    const err = await uploadMedia(file, fetcher).catch((e: unknown) => e);
    expect(err).toMatchObject({ status: 403 });
    expect(calls).toHaveLength(2);
  });
});

test('the list asks the server for the page and the search text', async () => {
  const page = { data: [{ ...item, use_count: 2 }], total: 51, total_bytes: 3 };
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media?limit=50&offset=50&q=boat': json(200, page),
  });
  const data = await new QueryClient().fetchQuery(mediaListQuery({ page: 2, q: 'boat' }, fetcher));
  expect(data).toEqual(page);
  expect(calls).toHaveLength(1);
});

test('the list sends the type, missing alt text and content language filters', async () => {
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media?limit=50&offset=0&type=image&missing_alt=true&lang=fr': json(200, { data: [], total: 0, total_bytes: 0 }),
  });
  await new QueryClient().fetchQuery(mediaListQuery({ page: 1, type: 'image', missingAlt: true, lang: 'fr' }, fetcher));
  expect(calls).toHaveLength(1);
});

test('the list sends the unused filter and the sort order', async () => {
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media?limit=50&offset=0&unused=true&sort=size': json(200, { data: [], total: 0, total_bytes: 0 }),
  });
  await new QueryClient().fetchQuery(mediaListQuery({ page: 1, unused: true, sort: 'size' }, fetcher));
  expect(calls).toHaveLength(1);
});

test('setFocalPoint sends the point, and null to go back to the centre', async () => {
  const { calls, fetcher } = fakeFetch({
    'PATCH /api/v1/admin/media/m1': json(200, { data: { ...item, focal_x: 0.25, focal_y: 0.75 } }),
  });
  expect((await setFocalPoint('m1', { x: 0.25, y: 0.75 }, fetcher)).focal_x).toBe(0.25);
  await setFocalPoint('m1', null, fetcher);
  expect(JSON.parse(String(mustAt(calls, 0).body))).toEqual({ focal_point: { x: 0.25, y: 0.75 } });
  expect(JSON.parse(String(mustAt(calls, 1).body))).toEqual({ focal_point: null });
});

test('saveMediaText puts alt text and caption in the content language', async () => {
  const { calls, fetcher } = fakeFetch({
    'PUT /api/v1/admin/media/m1/translations/fr': json(200, { data: { lang: 'fr', alt: 'Un bateau', caption: '', alt_fallback: false, caption_fallback: false } }),
  });
  expect((await saveMediaText('m1', 'fr', { alt: 'Un bateau', caption: '' }, fetcher)).alt).toBe('Un bateau');
  expect(JSON.parse(String(mustAt(calls, 0).body))).toEqual({ alt: 'Un bateau', caption: '' });
});

test('the list sends the open folder with the search', async () => {
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media?limit=50&offset=0&q=team&folder_id=f1': json(200, { data: [], total: 0, total_bytes: 0 }),
  });
  await new QueryClient().fetchQuery(mediaListQuery({ page: 1, q: 'team', folderId: 'f1' }, fetcher));
  expect(calls).toHaveLength(1);
});

test('folders list the top level as root and a folder by its id', async () => {
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media/folders?limit=100&parent_id=root': json(200, { data: [], total: 0 }),
    'GET /api/v1/admin/media/folders?limit=100&parent_id=f1': json(200, { data: [], total: 0 }),
  });
  const client = new QueryClient();
  await client.fetchQuery(mediaFoldersQuery(null, fetcher));
  await client.fetchQuery(mediaFoldersQuery('f1', fetcher));
  expect(calls).toHaveLength(2);
});

test('folders read every page, so the 101st subfolder is listed', async () => {
  const folder = (i: number) => ({ id: `f${i}`, name: `Folder ${i}`, parent_id: null, file_count: 0, folder_count: 0, created_at: '', updated_at: '' });
  const first = Array.from({ length: 100 }, (_, i) => folder(i));
  const { calls, fetcher } = fakeFetch({
    'GET /api/v1/admin/media/folders?limit=100&parent_id=root': json(200, { data: first, total: 101 }),
    'GET /api/v1/admin/media/folders?limit=100&parent_id=root&offset=100': json(200, { data: [folder(100)], total: 101 }),
  });
  const page = await new QueryClient().fetchQuery(mediaFoldersQuery(null, fetcher));
  expect(calls).toHaveLength(2);
  expect(page.data).toHaveLength(101);
  expect(page.data.at(-1)?.name).toBe('Folder 100');
});

describe('replaceMediaFile', () => {
  test('puts the file as multipart at the file address', async () => {
    const { calls, fetcher } = fakeFetch({
      'PUT /api/v1/admin/media/m1/file': json(200, { data: { ...item, width: 1200, height: 600, sha256: 'new' } }),
    });
    const saved = await replaceMediaFile('m1', file, fetcher);
    expect(saved.width).toBe(1200);
    const body = mustAt(calls, 0).body;
    expect(body).toBeInstanceOf(FormData);
    expect(body instanceof FormData && body.get('file')).toBeInstanceOf(File);
    expect(mustAt(calls, 0).headers.get('Content-Type')).toBeNull();
  });

  test('another type surfaces the server message', async () => {
    const { fetcher } = fakeFetch({
      'PUT /api/v1/admin/media/m1/file': json(422, { detail: 'Replacement must be the same file type as the original (image/png)' }),
    });
    const err = await replaceMediaFile('m1', file, fetcher).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err instanceof ApiError && err.message).toBe('Replacement must be the same file type as the original (image/png)');
  });
});

test('the preview address changes with the file hash, so a replaced file is fetched again', () => {
  expect(previewURL({ url: '/media/a.png', sha256: 'abc' })).toBe('/media/a.png?v=abc');
  expect(previewURL({ url: '/media/a.png', sha256: 'def' })).not.toBe(previewURL({ url: '/media/a.png', sha256: 'abc' }));
});

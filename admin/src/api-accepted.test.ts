/// <reference types="bun" />
import { afterEach, describe, expect, test } from 'bun:test';
import { api } from './api';

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

function respond(make: () => Response) {
  globalThis.fetch = Object.assign(async () => make(), { preconnect: realFetch.preconnect });
}

describe('api() and a 202', () => {
  test('an empty 202 resolves to undefined, whatever Content-Type it claims', async () => {
    respond(() => new Response(null, { status: 202, headers: { 'Content-Type': 'application/json' } }));
    expect(await api<void>('/deploys', { method: 'POST' })).toBeUndefined();
    respond(() => new Response('', { status: 202, headers: { 'Content-Type': 'text/plain' } }));
    expect(await api<void>('/deploys', { method: 'POST' })).toBeUndefined();
  });

  test('the plain Accepted text resolves to undefined', async () => {
    respond(() => new Response('Accepted', { status: 202 }));
    expect(await api<void>('/deploys', { method: 'POST' })).toBeUndefined();
    respond(() => new Response('Accepted', { status: 202, headers: { 'Content-Type': 'application/json' } }));
    expect(await api<void>('/deploys', { method: 'POST' })).toBeUndefined();
  });

  test('a 202 with a JSON body decodes, even without a JSON Content-Type', async () => {
    const body = { data: { two_factor_required: true } };
    respond(() => new Response(JSON.stringify(body), { status: 202, headers: { 'Content-Type': 'application/json' } }));
    expect(await api('/session', { method: 'POST' })).toEqual(body);
    respond(() => new Response(JSON.stringify(body), { status: 202, headers: { 'Content-Type': 'text/plain' } }));
    expect(await api('/session', { method: 'POST' })).toEqual(body);
  });

  test('other responses with a JSON body keep decoding, and a 204 stays empty', async () => {
    respond(() => new Response(JSON.stringify({ data: 1 }), { status: 200, headers: { 'Content-Type': 'text/plain' } }));
    expect(await api('/x')).toEqual({ data: 1 });
    respond(() => new Response(null, { status: 204 }));
    expect(await api('/x', { method: 'DELETE' })).toBeUndefined();
  });
});

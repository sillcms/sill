/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { PAGE_TYPE } from '../test-content-model';
import { publicAddress } from './public-address';

const page = { ...PAGE_TYPE, url_pattern: '/{slug}' };
const site = {
  site_url: 'https://example.org',
  languages: [
    { code: 'en', url_prefix: '', is_default: true, home: { type: 'page', slug: 'front' } },
    { code: 'de', url_prefix: 'deutsch', is_default: false, home: { type: 'page', slug: 'vorne' } },
    { code: 'fr', url_prefix: 'francais', is_default: false },
  ],
};

test('a configured homepage owns only its language root', () => {
  expect(publicAddress(site, page, 'page', 'en', 'front')).toBe('https://example.org/');
  expect(publicAddress(site, page, 'page', 'de', 'vorne')).toBe('https://example.org/deutsch/');
  expect(publicAddress(site, page, 'page', 'en', 'home')).toBe('https://example.org/home/');
  expect(publicAddress(site, page, 'page', 'de', 'home')).toBe('https://example.org/deutsch/home/');
});

test('a page named home is the homepage only when its language configures none', () => {
  expect(publicAddress(site, page, 'page', 'fr', 'home')).toBe('https://example.org/francais/');
  expect(publicAddress(site, page, 'page', 'de', 'about')).toBe('https://example.org/deutsch/about/');
});

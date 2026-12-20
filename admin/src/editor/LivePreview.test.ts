/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { frameSandbox } from './LivePreview';

describe('frameSandbox', () => {
  test('a site on another origin keeps its own origin, so its fonts and modules load', () => {
    expect(frameSandbox('https://site.test/preview/lp_x/', 'https://admin.site.test')).toBe('allow-scripts allow-same-origin');
  });

  test('a site on the admin origin stays opaque, so the page cannot lift its sandbox', () => {
    expect(frameSandbox('https://site.test/preview/lp_x/', 'https://site.test')).toBe('allow-scripts');
    expect(frameSandbox('/preview/lp_x/', 'https://site.test')).toBe('allow-scripts');
  });
});


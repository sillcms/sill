/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { type AdminLanguage, languageList } from './languages';

function lang(code: string, extra: Partial<AdminLanguage> = {}): AdminLanguage {
  return { code, name: code, url_prefix: code, is_default: false, active: true, direction: 'ltr', ...extra };
}

describe('languageList', () => {
  test('lists every site language even when no entry uses it yet', () => {
    const site = [lang('en', { is_default: true }), lang('fr'), lang('he', { direction: 'rtl' })];
    expect(languageList(site, [])).toEqual(['en', 'fr', 'he']);
    expect(languageList(site, ['en'])).toEqual(['en', 'fr', 'he']);
  });

  test('without the site list, falls back to the languages seen, deduplicated and sorted', () => {
    expect(languageList(undefined, ['fr', 'en', 'fr'])).toEqual(['en', 'fr']);
  });
});

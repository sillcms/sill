/// <reference types="bun" />
import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { Select } from './Select';

describe('Select', () => {
  test('the trigger is described by the help text', () => {
    const html = renderToStaticMarkup(<Select label="Status" options={[{ value: 'a', label: 'A' }]} description="Saved with the entry." />);
    const id = html.match(/<p id="([^"]+)" class="ui-help">/)?.[1];
    expect(id).toBeTruthy();
    expect(html).toContain(`aria-describedby="${id}"`);
  });
});

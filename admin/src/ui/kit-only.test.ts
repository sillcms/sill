import { describe, expect, test } from 'bun:test';
import { Glob } from 'bun';

// #311: screens use the kit's Dialog and Select. A native <dialog> rendered
// inside the entry editor nested its form in the editor's form, so Apply
// submitted the page; a raw <select> skips the kit's look and keyboard.
const src = new URL('..', import.meta.url).pathname;

async function rawControls(): Promise<string[]> {
  const found: string[] = [];
  for await (const file of new Glob('**/*.tsx').scan(src)) {
    if (file.startsWith('ui/')) continue;
    const text = await Bun.file(src + file).text();
    for (const tag of text.match(/<(dialog|select)[\s>/]/g) ?? []) found.push(`${file}: ${tag.trim()}`);
  }
  return found;
}

describe('kit only (#311)', () => {
  test('no screen renders a raw <dialog> or <select>', async () => {
    expect(await rawControls()).toEqual([]);
  });
});

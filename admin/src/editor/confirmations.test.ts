import { expect, test } from 'bun:test';

for (const file of ['EntryEditor.tsx', 'panels.tsx']) {
  test(`${file} uses accessible editor confirmations rather than browser prompts`, async () => {
    const source = await Bun.file(new URL(file, import.meta.url)).text();
    expect(source).not.toMatch(/window\.(?:confirm|alert|prompt)\s*\(/);
  });
}

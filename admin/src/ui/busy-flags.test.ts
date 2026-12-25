/// <reference types="bun" />
import { expect, test } from 'bun:test';
import { Glob } from 'bun';

// #1030: `disabled` drops the keyboard focus, so a running request goes in a
// button's `busy`. Inputs, choices and menu rows are not covered.
const src = new URL('..', import.meta.url).pathname;
// A first load: the button is off before anyone can reach it.
const firstLoad = /\b(detail|held)\.isPending\b/g;
const running = /isPending|isSubmitting|isFetching|isPlaceholderData|[bB]usy\b|\b(saving|sending|checking|working)\b/;

async function disabledWhileRunning(): Promise<string[]> {
  const found: string[] = [];
  for await (const file of new Glob('**/*.tsx').scan(src)) {
    if (file.includes('.test.') || file.startsWith('ui/kit/')) continue;
    const text = await Bun.file(src + file).text();
    for (const match of text.matchAll(/(?<![-\w])(?:disabled|prevDisabled|nextDisabled)=\{/g)) {
      let end = match.index + match[0].length;
      for (let depth = 1; depth && end < text.length; end++) depth += text[end] === '{' ? 1 : text[end] === '}' ? -1 : 0;
      const value = text.slice(match.index, end);
      const tag = [...text.slice(0, match.index).matchAll(/<([A-Za-z][\w.]*)/g)].at(-1)?.[1] ?? '';
      if (/^(button|Button|IconButton|Pressable|PrevNext)$/.test(tag) && running.test(value.replace(firstLoad, ''))) found.push(`${file}: <${tag} ${value}`);
    }
  }
  return found.sort();
}

test('no button is natively disabled for a running request: pass `busy` (#1030)', async () => {
  expect(await disabledWhileRunning()).toEqual([]);
});

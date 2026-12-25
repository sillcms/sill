/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Happy-dom resolves no logical properties, so this runs in Bun.WebView: the
// system WebKit on macOS and an installed Chrome or Chromium elsewhere.

function indents(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  const of = (dir: string) => {
    document.body.innerHTML = `<div class="ed"><div class="body-editor" data-dir="${dir}"><div role="toolbar" class="toolbar" style="width:100px">x</div><div class="pt-editor" dir="${dir}" style="width:600px"><div class="pt-li pt-li-bullet" style="--pt-level:2">Item</div></div></div></div>`;
    const item = getComputedStyle(document.querySelector('.pt-li') ?? document.body);
    const left = (sel: string) => document.querySelector(sel)?.getBoundingClientRect().left ?? 0;
    return { left: item.marginLeft, right: item.marginRight, toolbarPushedRight: left('.toolbar') > left('.body-editor') };
  };
  return JSON.stringify([of('ltr'), of('rtl')]);
}

test("a list item's indent and the toolbar are on the side the entry's text starts", async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = `${await read('../styles.css')}\n${await read('editor.css')}`;
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Direction</title>');
  expect(JSON.parse(String(await view.evaluate(`(${indents.toString()})(${JSON.stringify(css)})`)))).toEqual([
    { left: '48px', right: '0px', toolbarPushedRight: false },
    { left: '0px', right: '48px', toolbarPushedRight: true },
  ]);
}, 30_000);

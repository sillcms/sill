/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Happy-dom lays nothing out, so this runs in Bun.WebView: the system WebKit
// on macOS and an installed Chrome or Chromium elsewhere.

// Runs in the page: whether the top bar is what a finger meets at the top of
// the screen, for each thing a screen can put there.
function topBarOver(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  const contents = {
    raised: '<div style="position:fixed;inset:0;z-index:20"></div>',
    entrySheet: '<aside class="ed-side" data-sheet></aside>',
    fileSheet: '<aside class="ml-panel"></aside>',
  };
  const seen = Object.entries(contents).map(([name, html]) => {
    document.body.innerHTML = `<div id="root"><div class="shell"><div class="shell-main"><header class="shell-top"></header><main class="shell-page">${html}</main></div></div></div>`;
    return [name, document.elementFromPoint(195, 10)?.className === 'shell-top'];
  });
  return JSON.stringify(Object.fromEntries(seen));
}

test('on a phone the top bar covers what a screen raises, except a full-screen sheet', async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = (await Promise.all(['../ui/tokens.css', '../ui/ui.css', './shell.css', '../editor/editor.css', '../media-library.css'].map(read))).join('\n');
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Layers</title><body></body>');
  // After the page opens: Chrome counts its own toolbar in the size a new view is given.
  await view.resize(390, 844);
  const seen: unknown = JSON.parse(String(await view.evaluate(`(${topBarOver.toString()})(${JSON.stringify(css)})`)));
  expect(seen).toEqual({ raised: true, entrySheet: false, fileSheet: false });
}, 30_000);

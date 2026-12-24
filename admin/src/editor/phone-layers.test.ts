/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Happy-dom lays nothing out, so this runs in Bun.WebView: the system WebKit
// on macOS and an installed Chrome or Chromium elsewhere.

// Runs in the page: what lies on top where the editor's fixed parts meet the
// toolbar, for each place the toolbar can scroll to on a phone.
function layers(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  document.body.innerHTML = `
    <div id="root"><div class="shell"><div class="shell-main">
      <header class="shell-top"></header>
      <main class="shell-page"><div class="ed">
        <form class="ed-main"><div class="ed-doc">
          <div style="height:1000px"></div>
          <div class="body-editor">
            <div class="toolbar">${'<button type="button">Underline</button>'.repeat(8)}</div>
            <div class="sec-card" style="height:3000px"></div>
          </div>
        </div></form>
        <div class="ed-side-host"><aside class="ed-side"></aside></div>
        <div class="ed-phone-bar"><button type="button" class="ui-btn">Preview</button><button type="button" class="ui-btn ed-phone-primary">Publish</button></div>
      </div></main>
    </div></div></div>
    <div class="ui-menu-positioner" style="position:fixed;left:0;bottom:0"><div class="ui-menu" style="height:200px"></div></div>`;
  const find = (selector: string) => {
    const el = document.querySelector(selector);
    if (!el) throw new Error(`missing ${selector}`);
    return el;
  };
  const list = find('.ui-menu-positioner');
  const toolbar = find('.toolbar');
  const on = (el: Element, x: number, y: number) => el.contains(document.elementFromPoint(x, y));
  const middle = (selector: string) => {
    const el = find(selector);
    const box = el.getBoundingClientRect();
    return on(el, box.x + box.width / 2, box.y + box.height / 2);
  };

  const listOverBar = on(list, 60, innerHeight - 20);
  list.remove();

  const bar = find('.ed-phone-bar').getBoundingClientRect();
  scrollTo(0, toolbar.getBoundingClientRect().top - bar.top - 8);
  const overlap = toolbar.getBoundingClientRect().bottom > bar.top;
  const buttons = [middle('.ed-phone-bar .ui-btn'), middle('.ed-phone-primary')];

  scrollTo(0, 2000);
  const stuck = toolbar.getBoundingClientRect().top;
  const toolbarOverText = middle('.toolbar button');

  find('.ed-side').setAttribute('data-sheet', '');
  const sheet = [on(find('.ed-side'), 195, 10), on(find('.ed-side'), 195, innerHeight - 20)];

  return JSON.stringify({ width: innerWidth, height: innerHeight, listOverBar, overlap, buttons, stuck, toolbarOverText, sheet });
}

test('on a phone the bottom bar stays in front of the text toolbar', async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = (await Promise.all(['../ui/tokens.css', '../ui/ui.css', '../styles.css', '../shell/shell.css', './editor.css'].map(read))).join('\n');
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Layers</title><body></body>');
  // After the page opens: Chrome counts its own toolbar in the size a new view is given.
  await view.resize(390, 844);
  const seen: unknown = JSON.parse(String(await view.evaluate(`(${layers.toString()})(${JSON.stringify(css)})`)));
  expect(seen).toEqual({
    width: 390,
    height: 844,
    listOverBar: true,
    overlap: true,
    buttons: [true, true],
    stuck: 68,
    toolbarOverText: true,
    sheet: [true, true],
  });
}, 30_000);

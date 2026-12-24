/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Runs in the page: what lies on top at a corner that holds a message and an
// open phone menu, in the frame in which the backdrop enters.
function firstFrame(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  const add = (className: string, style: string) => {
    const el = document.body.appendChild(document.createElement('div'));
    el.className = className;
    el.setAttribute('style', style);
    return el;
  };
  const fill = 'position:fixed;inset:0;';
  const backdrop = add('ui-scrim ui-scrim-opaque', '');
  backdrop.setAttribute('data-starting-style', '');
  const dialog = add('ui-dlg', 'width:100px;height:100px');
  add('shell-drawer', fill);
  add('ui-toasts', fill);
  const { opacity, transitionDuration, transitionProperty } = getComputedStyle(backdrop);
  const box = dialog.getBoundingClientRect();
  return JSON.stringify({
    opacity,
    still: transitionProperty === 'none' || transitionDuration === '0s',
    corner: document.elementFromPoint(2, 2)?.className,
    middle: document.elementFromPoint(box.x + 50, box.y + 50)?.className,
  });
}

test('the backdrop after a sign-out hides the page, messages and the phone menu from its first frame', async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = `${await read('./tokens.css')}${await read('../shell/shell.css')}${await read('./ui.css')}`;
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Backdrop</title><body></body>');
  const seen: unknown = JSON.parse(String(await view.evaluate(`(${firstFrame.toString()})(${JSON.stringify(css)})`)));
  expect(seen).toEqual({ opacity: '1', still: true, corner: 'ui-scrim ui-scrim-opaque', middle: 'ui-dlg' });
}, 30_000);

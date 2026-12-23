/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';

async function focusBarOn(touchPoints: number) {
  const css = await Bun.file(new URL('editor.css', import.meta.url)).text();
  Object.defineProperty(window.navigator, 'maxTouchPoints', { value: touchPoints, configurable: true });
  const style = document.createElement('style');
  style.textContent = css;
  document.head.append(style);
  document.body.innerHTML = `<div class="ed" data-focus><div class="ed-focus-bar"><button type="button">Exit</button></div></div>`;
  const bar = document.querySelector('.ed-focus-bar');
  if (!(bar instanceof HTMLElement)) throw new Error('missing focus bar');
  const shown = { opacity: getComputedStyle(bar).opacity, pointerEvents: getComputedStyle(bar).pointerEvents };
  style.remove();
  document.body.replaceChildren();
  return shown;
}

test('the focus mode exit bar stays visible and tappable on a touch screen', async () => {
  try {
    expect(await focusBarOn(5)).toEqual({ opacity: '1', pointerEvents: 'auto' });
    expect(await focusBarOn(0)).toEqual({ opacity: '0', pointerEvents: 'none' });
  } finally {
    Object.defineProperty(window.navigator, 'maxTouchPoints', { value: 0, configurable: true });
  }
});

test('the comments panel is hidden by default in focus mode and becomes reachable when opened', async () => {
  const css = await Bun.file(new URL('editor.css', import.meta.url)).text();
  const style = document.createElement('style');
  style.textContent = css;
  document.head.append(style);
  document.body.innerHTML = `
    <div class="ed" data-focus data-panel="open">
      <form class="ed-main"></form>
      <div class="ed-side-host"><aside class="ed-side"></aside></div>
      <div class="ed-focus-bar"></div>
      <div class="ed-phone-bar"></div>
    </div>`;
  const ed = document.querySelector('.ed');
  const host = document.querySelector('.ed-side-host');
  const side = document.querySelector('.ed-side');
  if (!(ed instanceof HTMLElement) || !(host instanceof HTMLElement) || !(side instanceof HTMLElement)) throw new Error('missing editor fixture');

  expect(getComputedStyle(host).display).toBe('none');

  ed.setAttribute('data-focus-comments', '');
  expect(getComputedStyle(host).display).toBe('contents');
  expect(getComputedStyle(side).display).not.toBe('none');

  style.remove();
  document.body.replaceChildren();
});

test('the offer to restore kept edits shows in focus mode and in Visual', async () => {
  const css = await Bun.file(new URL('editor.css', import.meta.url)).text();
  const style = document.createElement('style');
  style.textContent = css;
  document.head.append(style);
  const shown = (attrs: string) => {
    document.body.innerHTML = `<div class="ed" ${attrs}><form class="ed-main"><div class="ed-doc"><div class="ed-tabs"></div><section class="ed-kept"></section></div></form></div>`;
    const display = (sel: string) => {
      const el = document.querySelector(sel);
      if (!el) throw new Error(`missing ${sel}`);
      return getComputedStyle(el).display;
    };
    return { kept: display('.ed-kept'), other: display('.ed-tabs') };
  };
  try {
    expect(shown('data-focus')).toEqual({ kept: 'grid', other: 'none' });
    expect(shown('data-view="visual"')).toEqual({ kept: 'grid', other: 'none' });
  } finally {
    style.remove();
    document.body.replaceChildren();
  }
});

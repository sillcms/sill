/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Happy-dom draws no list markers, so this runs in Bun.WebView: the system
// WebKit on macOS and an installed Chrome or Chromium elsewhere.

// With the marker inside the line, the text starts where its marker ends.
function markerWidths(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  const widths = ['', ' pt-li-check', ' pt-li-caveat'].map((kind) => {
    const list = document.body.appendChild(document.createElement('div'));
    const item = list.appendChild(document.createElement('div'));
    item.className = `pt-li pt-li-number${kind}`;
    item.textContent = 'Item';
    item.style.listStylePosition = 'inside';
    const range = document.createRange();
    range.selectNodeContents(item);
    return range.getBoundingClientRect().left - item.getBoundingClientRect().left;
  });
  return JSON.stringify(widths);
}

test('a numbered item marked as a check or a caveat shows its mark after the number', async () => {
  const css = await Bun.file(new URL('../styles.css', import.meta.url)).text();
  expect(css).toContain('list-style-type: "\\2713\\00a0";');
  expect(css).toContain('list-style-type: "!\\00a0";');
  expect(css).toContain('suffix: ".\\00a0\\2713\\00a0";');
  expect(css).toContain('suffix: ".\\00a0!\\00a0";');
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Markers</title>');
  const [plain = 0, check = 0, caveat = 0] = JSON.parse(String(await view.evaluate(`(${markerWidths.toString()})(${JSON.stringify(css)})`)));
  expect(plain).toBeGreaterThan(0);
  expect(check).toBeGreaterThan(plain + 4);
  expect(caveat).toBeGreaterThan(plain + 4);
  expect(check).not.toBe(caveat);
}, 30_000);

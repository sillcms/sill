/// <reference types="bun" />
import { expect, test } from 'bun:test';

// Runs in the page: the contrast of a disabled primary button's text with its
// fill, composited over the page exactly as its opacity paints it.
function measure(css: string): string {
  document.head.appendChild(document.createElement('style')).textContent = css;
  const channel = (color: string) => color.match(/\d+(?:\.\d+)?/g)?.slice(0, 3).map(Number) ?? [0, 0, 0];
  const over = (fg: number[], bg: number[], alpha: number) => fg.map((v, i) => alpha * v + (1 - alpha) * (bg[i] ?? 0));
  const luminance = (rgb: number[]) => {
    const linear = rgb.map((v) => {
      const c = v / 255;
      return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    const [r = 0, g = 0, b = 0] = linear;
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const contrast = (a: number[], b: number[]) => {
    const [high = 0, low = 0] = [luminance(a), luminance(b)].sort((x, y) => y - x);
    return (high + 0.05) / (low + 0.05);
  };
  const out: Record<string, { ratio: number; readable: boolean }> = {};
  for (const theme of ['light', 'dark']) {
    document.documentElement.dataset.theme = theme;
    document.body.style.background = 'var(--page)';
    document.body.innerHTML = '<button type="button" class="ui-btn ui-btn-primary" disabled>Publish changes</button>';
    const button = document.querySelector('button');
    if (!button) throw new Error('no button');
    const style = getComputedStyle(button);
    const page = channel(getComputedStyle(document.body).backgroundColor);
    const alpha = Number(style.opacity);
    const text = over(channel(style.color), page, alpha);
    const fill = over(channel(style.backgroundColor), page, alpha);
    const ratio = contrast(text, fill);
    out[theme] = { ratio: Math.round(ratio * 100) / 100, readable: ratio >= 4.5 };
  }
  return JSON.stringify(out);
}

test('a disabled primary button keeps readable contrast in light and dark mode', async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = `${await read('./tokens.css')}${await read('./ui.css')}`;
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Button</title><body></body>');
  const seen: unknown = JSON.parse(String(await view.evaluate(`(${measure.toString()})(${JSON.stringify(css)})`)));
  expect(seen).toEqual({
    light: { ratio: 4.69, readable: true },
    dark: { ratio: 5.49, readable: true },
  });
}, 30_000);

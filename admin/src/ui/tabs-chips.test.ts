/// <reference types="bun" />
import { afterAll, beforeAll, expect, test } from 'bun:test';

// The rules for tab rows and chips, measured by a browser.
let view: Bun.WebView;
beforeAll(async () => {
  const read = (path: string) => Bun.file(new URL(path, import.meta.url)).text();
  const css = `${await read('./tokens.css')}${await read('../styles.css')}${await read('./ui.css')}`
    // A page in the background never matches :focus-visible, so a class stands in for it.
    .replaceAll(':focus-visible', '.focus-visible');
  view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Tabs</title><body></body>');
  await view.evaluate(`document.head.appendChild(document.createElement('style')).textContent = ${JSON.stringify(css)}`);
}, 30_000);
afterAll(() => view.close());

const measure = async (script: string): Promise<unknown> => JSON.parse(String(await view.evaluate(`(async () => JSON.stringify(await (async () => {${script}})()))()`)));

// A row of six tabs in a frame `width` wide that starts 16 px into the page, as on a phone.
const row = (className: string, tab: string, width: number) => `
  document.body.innerHTML = '<div style="margin: 0 16px; width: ${width}px"><div class="${className}">' + '<button class="${tab}">Categories</button>'.repeat(6) + '</div></div>';
  const list = document.querySelector('.${className}');
  const tabs = [...list.children];
`;

for (const [className, tab] of [['ui-tabs', 'ui-tab'], ['ui-ptabs', 'ui-ptab']] as const) {
  test(`${className}: a tab's offset counts from the row, so the keyboard scrolls to its start`, async () => {
    expect(await measure(`${row(className, tab, 300)} return tabs[0].offsetParent === list;`)).toBe(true);
  });

  test(`${className}: the focus ring stays inside the row`, async () => {
    expect(
      await measure(`${row(className, tab, 300)}
        tabs[0].classList.add('focus-visible');
        const { outlineStyle, outlineWidth, outlineOffset } = getComputedStyle(tabs[0]);
        const reach = parseFloat(outlineWidth) + parseFloat(outlineOffset);
        const ring = tabs[0].getBoundingClientRect();
        const box = list.getBoundingClientRect();
        return { outlineStyle, cut: ring.left - reach < box.left || ring.top - reach < box.top || ring.bottom + reach > box.bottom };`),
    ).toEqual({ outlineStyle: 'solid', cut: false });
  });

  test(`${className}: an edge fades only while more tabs are beyond it`, async () => {
    // The scroll timeline takes its place in the next frame.
    const fades = `
      await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
      const style = getComputedStyle(list);
      return [style.getPropertyValue('--fade-start'), style.getPropertyValue('--fade-end')];`;
    expect(await measure(`${row(className, tab, 300)} ${fades}`)).toEqual(['0px', '32px']);
    expect(await measure(`${row(className, tab, 300)} list.scrollLeft = 9999; ${fades}`)).toEqual(['32px', '0px']);
    expect(await measure(`${row(className, tab, 1200)} ${fades}`)).toEqual(['0px', '0px']);
  });
}

test('nothing fades in a browser without scroll timelines', async () => {
  // An unknown property name is what such a browser sees.
  const known = JSON.stringify(await view.evaluate(`document.querySelector('style').textContent`));
  await view.evaluate(`document.querySelector('style').textContent = ${known}.replaceAll('animation-timeline', 'unknown-timeline')`);
  try {
    expect(
      await measure(`${row('ui-tabs', 'ui-tab', 300)}
        for (const animation of list.getAnimations()) animation.finish();
        const style = getComputedStyle(list);
        return [style.getPropertyValue('--fade-start'), style.getPropertyValue('--fade-end')];`),
    ).toEqual(['0px', '0px']);
  } finally {
    await view.evaluate(`document.querySelector('style').textContent = ${known}`);
  }
});

test('a long name wraps inside its chip, and a short chip keeps its height', async () => {
  expect(
    await measure(`
      document.body.innerHTML = '<div style="display: flex; flex-wrap: wrap; width: 220px"></div>';
      const names = ['International climate adaptation and resilience policy', 'Donaudampfschifffahrtselektrizitätenhauptbetriebswerk', 'Short'];
      const chips = names.map((name) => {
        const chip = document.body.firstChild.appendChild(document.createElement('span'));
        chip.className = 'ui-chip';
        chip.append(name, document.createElement('button'));
        return chip;
      });
      return chips.map((chip) => {
        const text = document.createRange();
        text.selectNode(chip.firstChild);
        const t = text.getBoundingClientRect();
        const c = chip.getBoundingClientRect();
        return { inside: t.left >= c.left && t.right <= c.right && t.top >= c.top && t.bottom <= c.bottom && c.width <= 220, height: c.height > 24 ? 'more lines' : c.height };
      });`),
  ).toEqual([
    { inside: true, height: 'more lines' },
    { inside: true, height: 'more lines' },
    { inside: true, height: 24 },
  ]);
});

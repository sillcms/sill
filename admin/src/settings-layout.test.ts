/// <reference types="bun" />
import { expect, test } from 'bun:test';

async function measure(css: string, width: number, height: number): Promise<string> {
  const frame = document.createElement('iframe');
  frame.width = String(width);
  frame.height = String(height);
  document.body.append(frame);
  const loaded = new Promise<void>((resolve) => { frame.onload = () => resolve(); });
  frame.srcdoc = `<style>${css}</style><main class="st-form"><div class="pg-card-b">
    <div class="ui-field"><span class="ui-label">Site icon</span><div class="pg-row">small.png</div><p class="pg-note">Choose a square PNG of at least 512 pixels.</p><p class="ui-error" role="alert">Site icon must be at least 512 × 512 pixels; the chosen file is 32 × 32 pixels</p></div>
    <div class="ui-field"><span class="ui-label">Default share image</span><div class="pg-row">missing.png</div><p class="pg-note">Used as og:image for entries without their own share image.</p><p class="ui-error" role="alert">default_share_image_id must be an image in the media library</p></div>
    <div class="ui-field"><label class="ui-label" for="text">Site name</label><input class="ui-inp" id="text" aria-describedby="help error"><div class="ui-help-row" id="help">The name of your site.</div><p class="ui-error" id="error" role="alert">Enter a site name.</p></div>
  </div></main>`;
  await loaded;
  const fields = frame.contentDocument?.querySelectorAll('.ui-field');
  if (!fields) throw new Error('Settings fields did not render');
  return JSON.stringify(Array.from(fields, (field) => {
    const help = field.querySelector('.pg-note, .ui-help-row')?.getBoundingClientRect();
    const error = field.querySelector('.ui-error')?.getBoundingClientRect();
    if (!help || !error) throw new Error('Help or error did not render');
    return { field: field.querySelector('.ui-label')?.textContent, gap: error.top - help.bottom };
  }));
}

test('settings help and errors occupy separate rows on desktop and phone', async () => {
  const css = (await Promise.all(['ui/tokens.css', 'ui/ui.css', 'styles.css', 'settings-layout.css'].map((path) => Bun.file(new URL(path, import.meta.url)).text()))).join('\n');
  await using view = new Bun.WebView({ backend: process.platform === 'darwin' ? 'webkit' : { type: 'chrome', url: false } });
  await view.navigate('data:text/html,<!doctype html><title>Settings errors</title>');
  for (const [width, height] of [[1440, 900], [390, 844]]) {
    const rows = JSON.parse(String(await view.evaluate(`(${measure.toString()})(${JSON.stringify(css)}, ${width}, ${height})`)));
    expect(rows).toHaveLength(3);
    for (const row of rows) expect(row.gap, `${row.field} at ${width}×${height}`).toBeGreaterThanOrEqual(0);
  }
}, 30_000);

/// <reference types="bun" />
import './test-dom';
import { afterEach, expect, test } from 'bun:test';
import { act, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { Button } from './ui/Button';
import { RadioCard, RadioGroup } from './ui/Choice';
import { Card } from './ui/Page';

let mounted: Root | undefined;
afterEach(async () => {
  await act(async () => mounted?.unmount());
  document.body.innerHTML = '';
});

// A settings card: Discard and Save only work while something differs.
function Settings() {
  const [saved, setSaved] = useState('off');
  const [choice, setChoice] = useState(saved);
  return (
    <main>
      <h1>Security</h1>
      <Card
        title="Policy"
        footer={
          <>
            <Button disabled={choice === saved} onClick={() => setChoice(saved)}>Discard</Button>
            <Button disabled={choice === saved} onClick={() => setSaved(choice)}>Save</Button>
          </>
        }
      >
        <RadioGroup label="Who" value={choice} onValueChange={setChoice}>
          <RadioCard value="off" title="Anyone" />
          <RadioCard value="watch" title="Watch only" />
          <RadioCard value="on" title="Only allowed" />
        </RadioGroup>
      </Card>
    </main>
  );
}

async function mount() {
  const host = document.createElement('div');
  document.body.append(host);
  mounted = createRoot(host);
  await act(async () => mounted?.render(<Settings />));
}
const options = () => [...document.querySelectorAll<HTMLElement>('[role="radio"]')];
// Which options Tab reaches, and which one is checked.
const tabStops = () => options().flatMap((o, i) => (o.tabIndex === 0 ? [i] : []));
const checked = () => options().findIndex((o) => o.getAttribute('aria-checked') === 'true');
async function pick(index: number) {
  await act(async () => {
    options()[index]?.focus();
    options()[index]?.click();
  });
}
async function press(label: string) {
  const button = [...document.querySelectorAll('button')].find((b) => b.textContent === label);
  if (!button) throw new Error(`no button ${label}`);
  await act(async () => {
    button.focus();
    button.click();
  });
}

for (const label of ['Discard', 'Save']) {
  test(`${label} leaves the focus in its card when it has nothing more to do`, async () => {
    await mount();
    await pick(2);
    await press(label);
    expect(document.activeElement?.textContent).toBe('Policy');
  });
}

test('Tab reaches the checked option, also after the choice was put back from outside', async () => {
  await mount();
  await pick(2);
  expect([checked(), tabStops()]).toEqual([2, [2]]);
  await press('Discard');
  expect([checked(), tabStops()]).toEqual([0, [0]]);
});

test('choosing an option keeps the focus on it', async () => {
  await mount();
  await pick(1);
  expect(document.activeElement).toBe(options()[1] ?? null);
});

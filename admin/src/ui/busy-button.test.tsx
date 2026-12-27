/// <reference types="bun" />
import '../test-dom';
import { afterEach, expect, test } from 'bun:test';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { Button, IconButton } from './Button';
import { Menu, MenuItem } from './Menu';

// #1030: a button that was natively disabled while its request ran dropped the
// keyboard focus to <body>. happy-dom keeps focus on a disabled element, so these
// check the attribute that makes a browser drop it.
afterEach(() => {
  document.body.innerHTML = '';
});

async function mount() {
  const host = document.createElement('main');
  document.body.append(host);
  const root = createRoot(host);
  return (node: React.ReactNode) => act(async () => root.render(node));
}
function button(name: string): HTMLButtonElement {
  const found = [...document.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent) === name);
  if (!found) throw new Error(`no button called ${name}`);
  return found;
}
const tick = () => act(async () => new Promise((resolve) => setTimeout(resolve, 10)));
const spoken = () => document.querySelector('[aria-live="polite"]')?.textContent;

test('a busy button stays focusable, ignores presses, sends no form and says it is busy', async () => {
  const render = await mount();
  let presses = 0;
  let submits = 0;
  const screen = (busy: boolean) => (
    <form onSubmit={(event) => { event.preventDefault(); submits++; }}>
      <Button type="submit" busy={busy} disabled={busy} onClick={() => presses++}>Save</Button>
    </form>
  );
  await render(screen(false));
  button('Save').focus();
  await render(screen(true));
  const save = button('Save');
  expect(save.disabled).toBe(false);
  expect(save.getAttribute('aria-disabled')).toBe('true');
  expect(save.getAttribute('aria-busy')).toBe('true');
  expect(spoken()).toBe('Busy: Save');
  await act(async () => save.click());
  expect([presses, submits]).toEqual([0, 0]);
  await render(screen(false));
  expect(document.activeElement).toBe(save);
  expect(save.hasAttribute('aria-disabled')).toBe(false);
  expect(spoken()).toBe('');
});

test('a button with nothing left to do is disabled and the focus moves to the heading above it', async () => {
  const render = await mount();
  const screen = (busy: boolean, dirty: boolean) => (
    <>
      <h1>Settings</h1>
      <section>
        <h2>Sender</h2>
        <Button busy={busy} disabled={!dirty}>Save</Button>
      </section>
      <h2>Later card</h2>
    </>
  );
  await render(screen(false, true));
  button('Save').focus();
  await render(screen(true, true));
  await render(screen(false, false));
  expect(button('Save').disabled).toBe(true);
  expect(document.activeElement?.textContent).toBe('Sender');
});

test('a top bar button with nothing left to do sends the focus to the page heading', async () => {
  const render = await mount();
  const screen = (busy: boolean, dirty: boolean) => (
    <>
      <Button busy={busy} disabled={!dirty}>Save changes</Button>
      <main>
        <h1>Cache</h1>
      </main>
    </>
  );
  await render(screen(false, true));
  button('Save changes').focus();
  await render(screen(true, true));
  await render(screen(false, false));
  expect(document.activeElement?.textContent).toBe('Cache');
});

test('a button that goes away with its result leaves the focus on the heading', async () => {
  const render = await mount();
  const screen = (state: 'idle' | 'busy' | 'gone') => (
    <section>
      <h2>Failed run</h2>
      {state !== 'gone' && <Button busy={state === 'busy'}>Resume</Button>}
    </section>
  );
  await render(screen('idle'));
  button('Resume').focus();
  await render(screen('busy'));
  await render(screen('gone'));
  await tick();
  expect(document.activeElement?.textContent).toBe('Failed run');
});

test('the focus is left alone once the person has moved on', async () => {
  const render = await mount();
  const screen = (busy: boolean, off: boolean) => (
    <>
      <h1>Settings</h1>
      <Button busy={busy} disabled={off}>Save</Button>
      <input aria-label="Name" />
    </>
  );
  await render(screen(false, false));
  button('Save').focus();
  await render(screen(true, false));
  document.querySelector('input')?.focus();
  await render(screen(false, true));
  expect(document.activeElement).toBe(document.querySelector('input'));
});

test('a busy menu trigger keeps the focus and opens nothing', async () => {
  const render = await mount();
  await render(
    <Menu label="Actions" trigger={<IconButton label="Actions" busy>⋯</IconButton>}>
      <MenuItem onClick={() => {}}>Delete</MenuItem>
    </Menu>,
  );
  const trigger = button('Actions');
  expect(trigger.disabled).toBe(false);
  await act(async () => {
    trigger.focus();
    trigger.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
    trigger.click();
  });
  await tick();
  expect(document.querySelector('[role="menu"]')).toBeNull();
  expect(spoken()).toBe('Busy: Actions');
});

test('the focus is left alone after a click on empty page, but not after the browser drops it', async () => {
  const render = await mount();
  const screen = (busy: boolean, off: boolean) => (
    <>
      <h1>Settings</h1>
      <Button busy={busy} disabled={off}>Save</Button>
    </>
  );
  // A click on nothing focusable: a blur with no related target.
  await render(screen(false, false));
  button('Save').focus();
  await render(screen(true, false));
  await act(async () => button('Save').blur());
  await render(screen(false, true));
  expect(document.activeElement).toBe(document.body);

  // A browser also blurs a button that was disabled under it, after the fact.
  await render(screen(false, false));
  button('Save').focus();
  await render(screen(true, false));
  const save = button('Save');
  await act(async () => {
    save.disabled = true;
    save.dispatchEvent(new FocusEvent('focusout', { bubbles: true }));
  });
  save.disabled = false;
  await render(screen(false, true));
  expect(document.activeElement?.textContent).toBe('Settings');
});

// As a browser does it: a button's keydown that nothing cancels presses it.
function keyDown(el: HTMLButtonElement, key: string, repeat: boolean) {
  return act(async () => {
    if (el.dispatchEvent(new KeyboardEvent('keydown', { key, repeat, bubbles: true, cancelable: true }))) el.click();
  });
}

test('a held Enter or Space starts nothing, on a button or a submit button', async () => {
  const render = await mount();
  let presses = 0;
  let submits = 0;
  let keys = 0;
  await render(
    <form onSubmit={(event) => { event.preventDefault(); submits++; }}>
      <Button onClick={() => presses++} onKeyDown={() => keys++}>Run</Button>
      <Button type="submit">Save</Button>
    </form>,
  );
  for (const key of ['Enter', ' ']) {
    await keyDown(button('Run'), key, true);
    await keyDown(button('Save'), key, true);
  }
  expect([presses, submits, keys]).toEqual([0, 0, 0]);
  await keyDown(button('Run'), 'Enter', false);
  await keyDown(button('Save'), 'Enter', false);
  expect([presses, submits, keys]).toEqual([1, 1, 1]);
});

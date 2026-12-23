/// <reference types="bun" />
import '../test-dom';
import { expect, test } from 'bun:test';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { type ShortEdit, ShortFieldPopover } from './ShortFieldPopover';

test('another field opened while the popover is still on screen shows its own text', async () => {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const show = (edit: ShortEdit) =>
    act(async () => root.render(<ShortFieldPopover edit={edit} open onSave={() => true} onClose={() => {}} returnFocus={() => null} />));
  const button = (opened: number, key: string, text: string): ShortEdit => ({
    opened,
    key,
    field: 'button.text',
    value: { kind: 'button', text, href: '/' },
    anchor: { getBoundingClientRect: () => new DOMRect(0, 0, 10, 10) },
  });
  const text = () => document.querySelector<HTMLInputElement>('.ed-short input[name="text"]')?.value;
  try {
    await show(button(1, 'first', 'Join'));
    expect(text()).toBe('Join');
    await show(button(2, 'second', 'Donate'));
    expect(text()).toBe('Donate');
  } finally {
    await act(async () => root.unmount());
    host.remove();
  }
});

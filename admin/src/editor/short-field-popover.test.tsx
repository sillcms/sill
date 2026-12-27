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

test('the button link takes a phone number without its spaces, and refuses what the site does', async () => {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const saved: unknown[] = [];
  const edit: ShortEdit = {
    opened: 1,
    key: 'cta',
    field: 'button.text',
    value: { kind: 'button', text: 'Call us', href: 'tel:+1 555 0100' },
    anchor: { getBoundingClientRect: () => new DOMRect(0, 0, 10, 10) },
  };
  const show = (next: ShortEdit) =>
    act(async () => root.render(<ShortFieldPopover edit={next} open onSave={(patch) => saved.push(patch) > 0} onClose={() => {}} returnFocus={() => null} />));
  const submit = () =>
    act(async () => {
      document.querySelector('.ed-short form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
      await new Promise((done) => setTimeout(done, 0));
    });
  try {
    await show(edit);
    await submit();
    expect(saved).toEqual([{ text: 'Call us', href: 'tel:+15550100' }]);
    for (const [i, href] of ['/docs\\guide/', 'https://example.com/a\\b'].entries()) {
      await show({ ...edit, opened: 2 + i, value: { kind: 'button', text: 'Read', href } });
      await submit();
      expect(saved.splice(1)).toEqual([{ text: 'Read', href }]);
    }
    // The site leaves out a new address with a backslash.
    const link = document.querySelectorAll<HTMLInputElement>('.ed-short input')[1];
    if (!link) throw new Error('no link field');
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(link, 'https://example.com/a\\c');
      link.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await submit();
    expect(saved).toHaveLength(1);
    for (const [i, href] of ['/\\example.com', 'https://a\\b/', 'javascript:alert(1)//\\', 'call us'].entries()) {
      await show({ ...edit, opened: 10 + i, value: { kind: 'button', text: 'Call us', href } });
      await submit();
      expect(saved).toHaveLength(1);
    }
    expect(document.querySelector('.ed-short')?.textContent).toContain('Use a site path like /about/, an http(s) address, mailto: or tel:, without spaces or backslashes. Write a lone % as %25.');
  } finally {
    await act(async () => root.unmount());
    host.remove();
  }
});

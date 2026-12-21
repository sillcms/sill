/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { act, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { FieldsResizer } from './FieldsResizer';
import { clampFields, fieldsFromKey, fieldsFromPointer, readFieldsWidth, writeFieldsWidth } from './fields-width';

const box = { left: 0, width: 1000 };

describe('fields width', () => {
  test('a drag to the far left narrows the fields panel to about 10 percent, to the right widens it', () => {
    expect(fieldsFromPointer(0, box, false)).toBe(10);
    expect(fieldsFromPointer(300, box, false)).toBe(30);
    expect(fieldsFromPointer(1000, box, false)).toBe(60);
  });
  test('in Visual the panel is on the right, so the same drag does the reverse', () => {
    expect(fieldsFromPointer(0, box, true)).toBe(60);
    expect(fieldsFromPointer(950, box, true)).toBe(10);
  });
  test('arrow keys step the border, Home and End go to the limits', () => {
    expect(fieldsFromKey('ArrowRight', 30, false)).toBe(32);
    expect(fieldsFromKey('ArrowLeft', 30, false)).toBe(28);
    expect(fieldsFromKey('ArrowLeft', 30, true)).toBe(32);
    expect(fieldsFromKey('Home', 30, false)).toBe(10);
    expect(fieldsFromKey('End', 30, false)).toBe(60);
    expect(fieldsFromKey('a', 30, false)).toBeNull();
    expect(fieldsFromKey('ArrowLeft', 10, false)).toBe(10);
  });
  test('the width is remembered and a bad value is ignored', () => {
    const data = new Map<string, string>();
    const storage = {
      getItem: (k: string) => data.get(k) ?? null,
      setItem: (k: string, v: string) => void data.set(k, v),
      removeItem: (k: string) => void data.delete(k),
    };
    expect(readFieldsWidth(storage)).toBeNull();
    writeFieldsWidth(12.4, storage);
    expect(readFieldsWidth(storage)).toBe(12);
    writeFieldsWidth(null, storage);
    expect(readFieldsWidth(storage)).toBeNull();
    data.set('sill.editor.fields-width', 'wide');
    expect(readFieldsWidth(storage)).toBeNull();
    expect(clampFields(500)).toBe(60);
  });
});

describe('FieldsResizer', () => {
  let host: HTMLDivElement;
  let root: Root;
  beforeEach(() => {
    host = document.createElement('div');
    document.body.append(host);
    root = createRoot(host);
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  function Harness({ onReset }: { onReset: () => void }) {
    const [value, setValue] = useState(30);
    return <FieldsResizer value={value} fieldsOnRight={false} onChange={setValue} onReset={() => { setValue(30); onReset(); }} />;
  }

  test('is a focusable vertical separator that announces its value, moves with the keys and resets on double-click', () => {
    let resets = 0;
    act(() => root.render(<Harness onReset={() => resets++} />));
    const bar = host.querySelector<HTMLElement>('[role="separator"]');
    if (!bar) throw new Error('no separator');
    expect(bar.getAttribute('aria-orientation')).toBe('vertical');
    expect(bar.tabIndex).toBe(0);
    expect(bar.getAttribute('aria-valuenow')).toBe('30');
    act(() => void bar.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('28');
    act(() => void bar.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('10');
    act(() => void bar.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('30');
    expect(resets).toBe(1);
  });
});

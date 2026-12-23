/// <reference types="bun" />
import '../test-dom';
import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { act, useLayoutEffect, useRef, useState } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { FieldsResizer } from './FieldsResizer';
import { clampFields, fieldsFromKey, fieldsFromPointer, minFieldsFor, readFieldsWidth, shownFields, writeFieldsWidth } from './fields-width';

const box = { left: 0, width: 2000 };

describe('fields width', () => {
  test('a drag to the far left narrows the fields panel to 10 percent, to the right widens it', () => {
    expect(fieldsFromPointer(0, box, false)).toBe(10);
    expect(fieldsFromPointer(600, box, false)).toBe(30);
    expect(fieldsFromPointer(2000, box, false)).toBe(60);
  });
  test('in Visual the panel is on the right, so the same drag does the reverse', () => {
    expect(fieldsFromPointer(0, box, true)).toBe(60);
    expect(fieldsFromPointer(1900, box, true)).toBe(10);
  });
  test('where 10 percent is under 160 px the minimum rises to 160 px', () => {
    expect(minFieldsFor(2000)).toBe(10);
    expect(minFieldsFor(1600)).toBe(10);
    expect(minFieldsFor(1200)).toBe(14);
    expect(minFieldsFor(860)).toBe(19);
    expect(minFieldsFor(0)).toBe(10);
    expect(fieldsFromPointer(0, { left: 0, width: 1200 }, false)).toBe(14);
    // A stored 10 on a narrower window is drawn and announced at that window's minimum.
    expect(shownFields(10, 1200)).toBe(14);
    expect(shownFields(30, 1200)).toBe(30);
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
  test('storage that throws is optional', () => {
    const storage = {
      getItem: () => {
        throw new Error('off');
      },
      setItem: () => {
        throw new Error('full');
      },
      removeItem: () => {
        throw new Error('off');
      },
    };
    expect(readFieldsWidth(storage)).toBeNull();
    expect(() => {
      writeFieldsWidth(30, storage);
      writeFieldsWidth(null, storage);
    }).not.toThrow();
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
    expect(bar.getAttribute('aria-valuetext')).toBe('30% of the editor');
    act(() => void bar.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true, cancelable: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('28');
    act(() => void bar.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('10');
    act(() => void bar.dispatchEvent(new MouseEvent('dblclick', { bubbles: true })));
    expect(bar.getAttribute('aria-valuenow')).toBe('30');
    expect(resets).toBe(1);
  });

  function Drag({ fieldsOnRight, seen }: { fieldsOnRight: boolean; seen: number[] }) {
    const [value, setValue] = useState(30);
    return (
      <FieldsResizer
        value={value}
        fieldsOnRight={fieldsOnRight}
        onChange={(n) => {
          seen.push(n);
          setValue(n);
        }}
        onReset={() => {}}
      />
    );
  }

  // Mounts the bar in a 1000 px wide box and records pointer capture calls.
  function mount(fieldsOnRight: boolean) {
    const seen: number[] = [];
    const captured: string[] = [];
    host.getBoundingClientRect = () => new DOMRect(0, 0, 1000, 0);
    act(() => root.render(<Drag fieldsOnRight={fieldsOnRight} seen={seen} />));
    const bar = host.querySelector<HTMLElement>('[role="separator"]');
    if (!bar) throw new Error('no separator');
    bar.setPointerCapture = (id: number) => void captured.push(`set${id}`);
    bar.releasePointerCapture = (id: number) => void captured.push(`release${id}`);
    const fire = (type: string, init: PointerEventInit & { clientX?: number }) =>
      act(() => void bar.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 7, button: 0, ...init })));
    return { bar, seen, captured, fire };
  }

  test('the editor is marked while a drag crosses the preview frame', () => {
    const { fire } = mount(false);
    expect(host.hasAttribute('data-resizing')).toBe(false);
    fire('pointerdown', { clientX: 300, buttons: 1 });
    expect(host.hasAttribute('data-resizing')).toBe(true);
    fire('pointermove', { clientX: 400, buttons: 1 });
    fire('pointerup', { clientX: 400, buttons: 0 });
    expect(host.hasAttribute('data-resizing')).toBe(false);
  });


  test('unmounting the separator during a drag unmarks the editor', () => {
    const { fire } = mount(false);
    fire('pointerdown', { clientX: 300, buttons: 1 });
    expect(host.hasAttribute('data-resizing')).toBe(true);
    act(() => root.render(null));
    expect(host.hasAttribute('data-resizing')).toBe(false);
  });

  test('dragging moves the width with the pointer, left panel', () => {
    const { bar, seen, captured, fire } = mount(false);
    fire('pointermove', { clientX: 400, buttons: 0 });
    expect(seen).toEqual([]);
    fire('pointerdown', { clientX: 300, buttons: 1 });
    expect(captured).toEqual(['set7']);
    fire('pointermove', { clientX: 400, buttons: 1 });
    expect(bar.getAttribute('aria-valuenow')).toBe('40');
    fire('pointerup', { clientX: 400, buttons: 0 });
    fire('pointermove', { clientX: 500, buttons: 1 });
    expect(seen).toEqual([40]);
  });

  test('dragging moves the width with the pointer, panel on the right', () => {
    const { bar, seen, fire } = mount(true);
    fire('pointerdown', { clientX: 700, buttons: 1 });
    fire('pointermove', { clientX: 800, buttons: 1 });
    expect(bar.getAttribute('aria-valuenow')).toBe('20');
    fire('pointermove', { clientX: 0, buttons: 1 });
    expect(bar.getAttribute('aria-valuenow')).toBe('60');
    fire('pointerup', { buttons: 0 });
    fire('pointermove', { clientX: 900, buttons: 1 });
    expect(seen).toEqual([20, 60]);
  });

  test('a cancelled drag, a lost capture, a window blur and a move with no button all end the drag', () => {
    for (const fieldsOnRight of [false, true]) {
      for (const end of ['pointercancel', 'lostpointercapture', 'blur', 'nobutton']) {
        const { seen, fire } = mount(fieldsOnRight);
        fire('pointerdown', { clientX: 300, buttons: 1 });
        fire('pointermove', { clientX: 400, buttons: 1 });
        expect(seen.length).toBe(1);
        if (end === 'blur') act(() => void window.dispatchEvent(new Event('blur')));
        else if (end === 'nobutton') fire('pointermove', { clientX: 500, buttons: 0 });
        else fire(end, { buttons: 0 });
        fire('pointermove', { clientX: 600, buttons: 1 });
        fire('pointermove', { clientX: 700, buttons: 0 });
        expect(seen.length).toBe(1);
        act(() => root.render(null));
      }
    }
  });

  // Like the editor: the bar's value is the share drawn, raised to the minimum for the width.
  function Editor({ width, seen }: { width: number; seen: number[] }) {
    const [stored, setStored] = useState(30);
    const shown = shownFields(stored, width);
    const ref = useRef<HTMLDivElement>(null);
    useLayoutEffect(() => ref.current?.style.setProperty('--ed-fields', `${shown}%`));
    return (
      <div ref={ref}>
        <FieldsResizer
          value={shown}
          min={minFieldsFor(width)}
          fieldsOnRight={false}
          onChange={(n) => {
            seen.push(n);
            setStored(n);
          }}
          onReset={() => {}}
        />
      </div>
    );
  }

  test('after a drag to the minimum the drawn width, aria-valuenow and the stored value agree', () => {
    for (const [width, min] of [[1200, 14], [860, 19], [2000, 10]] as const) {
      const seen: number[] = [];
      host.getBoundingClientRect = () => new DOMRect(0, 0, width, 0);
      act(() => root.render(<Editor width={width} seen={seen} />));
      const panel = host.firstElementChild;
      if (!(panel instanceof HTMLElement)) throw new Error('no panel');
      panel.getBoundingClientRect = () => new DOMRect(0, 0, width, 0);
      const bar = host.querySelector<HTMLElement>('[role="separator"]');
      if (!bar) throw new Error('no separator');
      bar.setPointerCapture = () => {};
      const fire = (type: string, clientX: number, buttons: number) =>
        act(() => void bar.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 1, button: 0, buttons, clientX })));
      fire('pointerdown', 300, 1);
      fire('pointermove', 0, 1);
      fire('pointerup', 0, 0);
      const drawn = parseFloat(panel.style.getPropertyValue('--ed-fields'));
      expect(seen.at(-1)).toBe(min);
      expect(bar.getAttribute('aria-valuenow')).toBe(String(min));
      expect(bar.getAttribute('aria-valuemin')).toBe(String(min));
      expect(drawn).toBe(min);
      expect((drawn / 100) * width).toBeGreaterThanOrEqual(width < 1600 ? 160 : 0);
      act(() => void bar.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true, cancelable: true })));
      expect(bar.getAttribute('aria-valuenow')).toBe(String(min));
      act(() => root.render(null));
    }
  });

  test('another pointer neither starts nor ends the active drag', () => {
    const { seen, captured, fire } = mount(false);
    fire('pointerdown', { clientX: 300, buttons: 1 });
    fire('pointermove', { clientX: 400, buttons: 1, pointerId: 9 });
    fire('pointerdown', { clientX: 900, buttons: 1, pointerId: 9 });
    expect(captured).toEqual(['set7']);
    for (const end of ['pointerup', 'pointercancel', 'lostpointercapture']) {
      fire(end, { clientX: 500, buttons: 0, pointerId: 9 });
      fire('pointermove', { clientX: 500, buttons: 1 });
    }
    expect(seen).toEqual([50, 50, 50]);
    fire('pointerup', { clientX: 500, buttons: 0 });
    fire('pointermove', { clientX: 600, buttons: 1 });
    expect(seen).toEqual([50, 50, 50]);
  });
});

/// <reference types="bun" />
import { Dialog as BaseDialog } from '@base-ui/react/dialog';
import { describe, expect, mock, test } from 'bun:test';
import { isValidElement, type ReactNode } from 'react';
import { Dialog } from './Overlay';

type Props = { children?: ReactNode; className?: string; onSubmit?: (e: { stopPropagation: () => void }) => void; role?: string };

function findPopup(node: ReactNode): Props | undefined {
  if (Array.isArray(node)) {
    for (const child of node) {
      const hit = findPopup(child);
      if (hit) return hit;
    }
    return undefined;
  }
  if (!isValidElement<Props>(node)) return undefined;
  if (node.type === BaseDialog.Popup) return node.props;
  return findPopup(node.props.children);
}

describe('Dialog (#311)', () => {
  test('a submit inside the dialog stops there and never reaches the entry editor form', () => {
    const popup = findPopup(Dialog({ open: true, title: 'Link', children: 'body' }));
    const stopPropagation = mock(() => {});
    popup?.onSubmit?.({ stopPropagation });
    expect(stopPropagation).toHaveBeenCalledTimes(1);
  });

  test('role defaults to dialog and can be alertdialog', () => {
    expect(findPopup(Dialog({ title: 'Link' }))?.role).toBe('dialog');
    expect(findPopup(Dialog({ title: 'Changed elsewhere', role: 'alertdialog' }))?.role).toBe('alertdialog');
  });

  test('an end placement gets its drawer class', () => {
    expect(findPopup(Dialog({ title: 'Quick edit', placement: 'end' }))?.className).toContain('ui-dlg-end');
  });
});

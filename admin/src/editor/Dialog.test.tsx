import { afterAll, beforeAll, expect, mock, test } from 'bun:test';
import { Window } from 'happy-dom';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { Dialog } from './Dialog';

const dom = new Window();
const saved = { window: globalThis.window, document: globalThis.document };

beforeAll(() => {
  Object.assign(globalThis, { window: dom, document: dom.document, IS_REACT_ACT_ENVIRONMENT: true });
});

afterAll(async () => {
  Object.assign(globalThis, saved, { IS_REACT_ACT_ENVIRONMENT: false });
  await dom.happyDOM.close();
});

// The link and image dialogs sit inside the entry form. A nested form made
// Apply submit the entry form and reload the page (#311).
test("a dialog's form submits on its own, not the form the dialog sits in", async () => {
  const outer = mock();
  const inner = mock();
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <form
        onSubmit={(e) => {
          e.preventDefault();
          outer();
        }}
      >
        <Dialog open title="Link" onClose={() => undefined}>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              inner();
            }}
          >
            <button type="submit">Apply</button>
          </form>
        </Dialog>
      </form>,
    ),
  );
  const apply = document.querySelector<HTMLButtonElement>('dialog button');
  expect(apply?.form?.parentElement?.closest('form')).toBeNull();
  await act(async () => apply?.click());
  expect(inner).toHaveBeenCalledTimes(1);
  expect(outer).not.toHaveBeenCalled();
  await act(async () => root.unmount());
});

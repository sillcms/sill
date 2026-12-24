import { expect, test } from "bun:test";
import { closeForSamePageFragment, installDialogStateSync, moveOpenFallbackToDialog, runDialogCommand, supportsInvokers, syncDialogButtons } from "./dialog-buttons";

function fakeDialog(open: boolean) {
  const calls: string[] = [];
  return { calls, dialog: { open, showModal: () => void calls.push("showModal"), close: () => void calls.push("close") } };
}

test("the fallback opens a closed dialog as a modal and closes an open one", () => {
  const closed = fakeDialog(false);
  runDialogCommand("show-modal", closed.dialog);
  runDialogCommand("close", closed.dialog);
  expect(closed.calls).toEqual(["showModal"]);

  const open = fakeDialog(true);
  runDialogCommand("show-modal", open.dialog);
  runDialogCommand("toggle-popover", open.dialog);
  runDialogCommand("close", open.dialog);
  expect(open.calls).toEqual(["close"]);
});

test("the fallback keeps only the opening button's expanded state with its dialog", () => {
  const button = (commandfor: string, command: string) => {
    const attributes = new Map([
      ["commandfor", commandfor],
      ["command", command],
    ]);
    return {
      attributes,
      state: {
        getAttribute: (name: string) => attributes.get(name) ?? null,
        setAttribute: (name: string, value: string) => void attributes.set(name, value),
      },
    };
  };
  const open = button("menu", "show-modal");
  const close = button("menu", "close");
  const other = button("other", "show-modal");
  syncDialogButtons([open.state, close.state, other.state], { id: "menu", open: true });
  expect(open.attributes.get("aria-expanded")).toBe("true");
  expect(close.attributes.has("aria-expanded")).toBe(false);
  expect(other.attributes.has("aria-expanded")).toBe(false);
  syncDialogButtons([open.state, close.state, other.state], { id: "menu", open: false });
  expect(open.attributes.get("aria-expanded")).toBe("false");
});

test("dialog open and close events update the opener's expanded state", () => {
  const attributes = new Map([
    ["commandfor", "menu"],
    ["command", "show-modal"],
  ]);
  const button = {
    getAttribute: (name: string) => attributes.get(name) ?? null,
    setAttribute: (name: string, value: string) => void attributes.set(name, value),
  };
  const listeners = new Map<string, () => void>();
  const dialog = {
    id: "menu",
    open: false,
    addEventListener(type: "close" | "toggle", listener: () => void) {
      listeners.set(type, listener);
    },
  };
  installDialogStateSync([button], dialog);
  expect(attributes.get("aria-expanded")).toBe("false");

  dialog.open = true;
  listeners.get("toggle")?.();
  expect(attributes.get("aria-expanded")).toBe("true");

  dialog.open = false;
  listeners.get("close")?.();
  expect(attributes.get("aria-expanded")).toBe("false");
});

test("a same-page fragment navigation closes the dialog, and other navigation does not", () => {
  for (const href of ["/#contact", "#contact", "/#", "#"]) {
    const fragment = fakeDialog(true);
    expect(closeForSamePageFragment({ href }, fragment.dialog, "https://example.test/")).toBe(true);
    expect(fragment.calls).toEqual(["close"]);
  }

  for (const href of ["/about/#contact", "https://other.test/#contact", "/", "/?filter=on#contact"]) {
    const other = fakeDialog(true);
    expect(closeForSamePageFragment({ href }, other.dialog, "https://example.test/")).toBe(false);
    expect(other.calls).toEqual([]);
  }
});

test("an open plain menu moves its open state and focus to the dialog", () => {
  const fallback = { open: true };
  const enhanced = fakeDialog(false);
  let focused = 0;
  expect(moveOpenFallbackToDialog(fallback, enhanced.dialog, { focus: () => void focused++ })).toBe(true);
  expect(fallback.open).toBe(false);
  expect(enhanced.calls).toEqual(["showModal"]);
  expect(focused).toBe(1);

  const closedFallback = { open: false };
  const closedDialog = fakeDialog(false);
  expect(moveOpenFallbackToDialog(closedFallback, closedDialog.dialog, null)).toBe(false);
  expect(closedDialog.calls).toEqual([]);
});

test("invoker support is detected on the button prototype", () => {
  expect(supportsInvokers({ commandForElement: null })).toBe(true);
  expect(supportsInvokers({})).toBe(false);
});

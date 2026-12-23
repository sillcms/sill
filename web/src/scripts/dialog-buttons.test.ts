import { expect, test } from "bun:test";
import { runDialogCommand, supportsInvokers, syncDialogButtons } from "./dialog-buttons";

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

test("the fallback stays out of the way where invoker commands work", () => {
  expect(supportsInvokers({ commandForElement: null })).toBe(true);
  expect(supportsInvokers({})).toBe(false);
});
